//! Software H.264 decoding through FFmpeg. Frames stay in YUV; the GPU does the
//! colour conversion.

use std::ptr;

use crate::{control::VideoSize, ffi};

/// The layout of one packed YUV 4:2:0 frame.
#[derive(Clone, Copy, PartialEq, Eq)]
pub struct Picture {
    pub size: VideoSize,
    pub full_range: bool,
    pub bt709: bool,
}

impl Picture {
    pub fn chroma(&self) -> (usize, usize) {
        (
            self.size.width.div_ceil(2) as usize,
            self.size.height.div_ceil(2) as usize,
        )
    }
}

pub struct VideoDecoder {
    ctx: *mut ffi::AVCodecContext,
    frame: *mut ffi::AVFrame,
    packet: *mut ffi::AVPacket,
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
                config: None,
            })
        }
    }

    /// Decodes one packet. Config packets are remembered and prepended to key
    /// frames, matching scrcpy's demuxer. If a frame came out, its planes are
    /// packed into `out` (Y, then U, then V) and its layout is returned.
    pub fn decode(
        &mut self,
        payload: &[u8],
        pts: i64,
        key: bool,
        config: bool,
        out: &mut Vec<u8>,
    ) -> Result<Option<Picture>, String> {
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
            if ret == ffi::EAGAIN {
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
            if ret < 0 && ret != ffi::EAGAIN {
                return Err(format!("could not send a video packet: {ret}"));
            }
            let latest = self.drain(out)?;
            Ok(latest)
        }
    }

    unsafe fn drain(&mut self, out: &mut Vec<u8>) -> Result<Option<Picture>, String> {
        let mut latest = None;
        loop {
            let ret = unsafe { ffi::avcodec_receive_frame(self.ctx, self.frame) };
            if ret == ffi::EAGAIN || ret == ffi::EOF {
                break;
            }
            if ret < 0 {
                return Err(format!("could not receive a video frame: {ret}"));
            }
            latest = Some(unsafe { self.pack_frame(out)? });
            unsafe { ffi::av_frame_unref(self.frame) };
        }
        Ok(latest)
    }

    unsafe fn pack_frame(&mut self, out: &mut Vec<u8>) -> Result<Picture, String> {
        unsafe {
            let frame = &*self.frame;
            let (w, h) = (frame.width, frame.height);
            if w <= 0 || h <= 0 {
                return Err("decoder returned an empty frame".into());
            }
            if frame.format != ffi::AVPixelFormat_AV_PIX_FMT_YUV420P
                && frame.format != ffi::AVPixelFormat_AV_PIX_FMT_YUVJ420P
            {
                return Err(format!("unsupported pixel format {}", frame.format));
            }
            let picture = Picture {
                size: VideoSize::new(w as u32, h as u32),
                full_range: frame.color_range == ffi::AVColorRange_AVCOL_RANGE_JPEG
                    || frame.format == ffi::AVPixelFormat_AV_PIX_FMT_YUVJ420P,
                bt709: frame.colorspace == ffi::AVColorSpace_AVCOL_SPC_BT709,
            };
            out.clear();
            let (cw, ch) = picture.chroma();
            for (plane, width, height) in [(0, w as usize, h as usize), (1, cw, ch), (2, cw, ch)] {
                let data = frame.data[plane];
                let stride = frame.linesize[plane] as isize;
                if data.is_null() {
                    return Err("decoder returned a frame without pixels".into());
                }
                for row in 0..height {
                    let line = data.offset(row as isize * stride);
                    out.extend_from_slice(std::slice::from_raw_parts(line, width));
                }
            }
            Ok(picture)
        }
    }
}

impl Drop for VideoDecoder {
    fn drop(&mut self) {
        unsafe {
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
