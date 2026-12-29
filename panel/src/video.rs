//! Software H.264 decoding through FFmpeg, with swscale to RGBA.

use std::{ffi::c_void, ptr};

use crate::{control::VideoSize, ffi};

const EAGAIN: i32 = -11;

pub struct VideoDecoder {
    ctx: *mut ffi::AVCodecContext,
    frame: *mut ffi::AVFrame,
    packet: *mut ffi::AVPacket,
    sws: *mut ffi::SwsContext,
    sws_key: (i32, i32, i32),
    config: Option<Vec<u8>>,
}

unsafe impl Send for VideoDecoder {}

impl VideoDecoder {
    pub fn new() -> Result<Self, String> {
        unsafe {
            let codec = ffi::avcodec_find_decoder(ffi::AVCodecID_AV_CODEC_ID_H264);
            if codec.is_null() {
                return Err("FFmpeg has no H.264 decoder".into());
            }
            let ctx = ffi::avcodec_alloc_context3(codec);
            if ctx.is_null() {
                return Err("could not allocate the video decoder".into());
            }
            let params = ffi::avcodec_parameters_alloc();
            if params.is_null() {
                ffi::avcodec_free_context(&mut { ctx } as *mut _);
                return Err("could not allocate codec parameters".into());
            }
            (*params).codec_type = ffi::AVMediaType_AVMEDIA_TYPE_VIDEO;
            (*params).codec_id = ffi::AVCodecID_AV_CODEC_ID_H264;
            let r = ffi::avcodec_parameters_to_context(ctx, params);
            ffi::avcodec_parameters_free(&mut { params } as *mut _);
            if r < 0 {
                let mut ctx = ctx;
                ffi::avcodec_free_context(&mut ctx);
                return Err(format!("could not set video codec parameters: {r}"));
            }
            (*ctx).flags |= ffi::AV_CODEC_FLAG_LOW_DELAY as i32;
            let r = ffi::avcodec_open2(ctx, codec, ptr::null_mut());
            if r < 0 {
                let mut ctx = ctx;
                ffi::avcodec_free_context(&mut ctx);
                return Err(format!("could not open the H.264 decoder: {r}"));
            }
            let frame = ffi::av_frame_alloc();
            let packet = ffi::av_packet_alloc();
            if frame.is_null() || packet.is_null() {
                let mut ctx = ctx;
                ffi::avcodec_free_context(&mut ctx);
                if !frame.is_null() {
                    let mut f = frame;
                    ffi::av_frame_free(&mut f);
                }
                if !packet.is_null() {
                    let mut p = packet;
                    ffi::av_packet_free(&mut p);
                }
                return Err("could not allocate decoder buffers".into());
            }
            Ok(Self {
                ctx,
                frame,
                packet,
                sws: ptr::null_mut(),
                sws_key: (0, 0, -1),
                config: None,
            })
        }
    }

    /// Decodes one packet. Config packets are remembered and prepended to key
    /// frames, matching scrcpy's demuxer. Returns the decoded RGBA frame in
    /// `out`, with its size, if one came out.
    pub fn decode(
        &mut self,
        payload: &[u8],
        pts: i64,
        key: bool,
        config: bool,
        out: &mut Vec<u8>,
    ) -> Result<Option<VideoSize>, String> {
        if config {
            self.config = Some(payload.to_vec());
            return Ok(None);
        }
        let combined = match (&self.config, key) {
            (Some(cfg), true) => {
                let mut v = Vec::with_capacity(cfg.len() + payload.len());
                v.extend_from_slice(cfg);
                v.extend_from_slice(payload);
                Some(v)
            }
            _ => None,
        };
        let data = combined.as_deref().unwrap_or(payload);
        if data.is_empty() {
            return Ok(None);
        }
        unsafe {
            let mut ret = ffi::av_new_packet(self.packet, data.len() as i32);
            if ret < 0 {
                return Err(format!("could not allocate a video packet: {ret}"));
            }
            ptr::copy_nonoverlapping(data.as_ptr(), (*self.packet).data, data.len());
            (*self.packet).pts = pts;
            (*self.packet).dts = pts;
            (*self.packet).flags = if key { ffi::AV_PKT_FLAG_KEY as i32 } else { 0 };
            ret = ffi::avcodec_send_packet(self.ctx, self.packet);
            ffi::av_packet_unref(self.packet);
            if ret == EAGAIN {
                // Drain, then retry the packet once.
                let _ = self.drain(out)?;
                let mut retry = ffi::av_new_packet(self.packet, data.len() as i32);
                if retry >= 0 {
                    ptr::copy_nonoverlapping(data.as_ptr(), (*self.packet).data, data.len());
                    (*self.packet).pts = pts;
                    (*self.packet).dts = pts;
                    (*self.packet).flags = if key { ffi::AV_PKT_FLAG_KEY as i32 } else { 0 };
                    retry = ffi::avcodec_send_packet(self.ctx, self.packet);
                    ffi::av_packet_unref(self.packet);
                    ret = retry;
                }
            }
            if ret < 0 && ret != EAGAIN {
                return Err(format!("could not send a video packet: {ret}"));
            }
            let latest = self.drain(out)?;
            Ok(latest)
        }
    }

    unsafe fn drain(&mut self, out: &mut Vec<u8>) -> Result<Option<VideoSize>, String> {
        let mut latest = None;
        loop {
            let ret = unsafe { ffi::avcodec_receive_frame(self.ctx, self.frame) };
            if ret == EAGAIN || ret == -541478725 {
                break;
            }
            if ret < 0 {
                return Err(format!("could not receive a video frame: {ret}"));
            }
            let size = unsafe { self.scale_frame(out)? };
            latest = Some(size);
            unsafe { ffi::av_frame_unref(self.frame) };
        }
        Ok(latest)
    }

    unsafe fn scale_frame(&mut self, out: &mut Vec<u8>) -> Result<VideoSize, String> {
        unsafe {
            let w = (*self.frame).width;
            let h = (*self.frame).height;
            let fmt = (*self.frame).format;
            if w <= 0 || h <= 0 {
                return Err("decoder returned an empty frame".into());
            }
            if (*self.frame).data[0].is_null() {
                return Err("decoder returned a frame without pixels".into());
            }
            let key = (w, h, fmt);
            if self.sws.is_null() || self.sws_key != key {
                if !self.sws.is_null() {
                    ffi::sws_freeContext(self.sws);
                }
                self.sws = ffi::sws_getContext(
                    w,
                    h,
                    fmt as ffi::AVPixelFormat,
                    w,
                    h,
                    ffi::AVPixelFormat_AV_PIX_FMT_RGBA,
                    ffi::SwsFlags_SWS_BILINEAR as i32,
                    ptr::null_mut(),
                    ptr::null_mut(),
                    ptr::null(),
                );
                if self.sws.is_null() {
                    return Err("could not create the video scaler".into());
                }
                self.sws_key = key;
            }
            out.resize((w as usize) * (h as usize) * 4, 0);
            let mut dst_data = [out.as_mut_ptr(); 4];
            let mut dst_linesize = [w * 4; 4];
            let r = ffi::sws_scale(
                self.sws,
                (*self.frame).data.as_ptr() as *const *const u8,
                (*self.frame).linesize.as_ptr(),
                0,
                h,
                dst_data.as_mut_ptr(),
                dst_linesize.as_mut_ptr(),
            );
            if r != h {
                return Err(format!("video scaler returned {r} rows, expected {h}"));
            }
            Ok(VideoSize::new(w as u32, h as u32))
        }
    }
}

impl Drop for VideoDecoder {
    fn drop(&mut self) {
        unsafe {
            if !self.sws.is_null() {
                ffi::sws_freeContext(self.sws);
            }
            if !self.packet.is_null() {
                let mut p = self.packet;
                ffi::av_packet_free(&mut p);
            }
            if !self.frame.is_null() {
                let mut f = self.frame;
                ffi::av_frame_free(&mut f);
            }
            if !self.ctx.is_null() {
                let mut c = self.ctx;
                ffi::avcodec_free_context(&mut c);
            }
        }
    }
}

#[allow(dead_code)]
fn _void(_: *mut c_void) {}
