//! H.264 decoding through FFmpeg, on the GPU with VAAPI where it works and in
//! software otherwise. Frames stay in YUV; the renderer converts the colours.

use std::ptr;

use crate::{control::VideoSize, ffi};

/// The layout of one packed YUV 4:2:0 frame. The chroma is either two planes
/// (software decoding) or one interleaved plane (NV12, from the GPU).
#[derive(Clone, Copy, PartialEq, Eq)]
pub struct Picture {
    pub size: VideoSize,
    pub full_range: bool,
    pub bt709: bool,
    pub nv12: bool,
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
    /// Where a GPU frame is copied to for upload.
    copy: *mut ffi::AVFrame,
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
            use_vaapi(ctx);
            let r = ffi::avcodec_open2(ctx, codec, ptr::null_mut());
            if r < 0 {
                let mut ctx = ctx;
                ffi::avcodec_free_context(&mut ctx);
                return Err(format!("could not open the H.264 decoder: {r}"));
            }
            let frame = ffi::av_frame_alloc();
            let packet = ffi::av_packet_alloc();
            let copy = ffi::av_frame_alloc();
            if frame.is_null() || packet.is_null() || copy.is_null() {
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
                if !copy.is_null() {
                    let mut c = copy;
                    ffi::av_frame_free(&mut c);
                }
                return Err("could not allocate decoder buffers".into());
            }
            Ok(Self {
                ctx,
                frame,
                packet,
                copy,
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
            let mut frame = &*self.frame;
            let (full_range, bt709) = (
                frame.color_range == ffi::AVColorRange_AVCOL_RANGE_JPEG
                    || frame.format == ffi::AVPixelFormat_AV_PIX_FMT_YUVJ420P,
                frame.colorspace == ffi::AVColorSpace_AVCOL_SPC_BT709,
            );
            if frame.format == ffi::AVPixelFormat_AV_PIX_FMT_VAAPI {
                ffi::av_frame_unref(self.copy);
                let r = ffi::av_hwframe_transfer_data(self.copy, self.frame, 0);
                if r < 0 {
                    return Err(format!("could not copy a frame from the GPU: {r}"));
                }
                frame = &*self.copy;
            }
            let nv12 = frame.format == ffi::AVPixelFormat_AV_PIX_FMT_NV12;
            if !nv12
                && frame.format != ffi::AVPixelFormat_AV_PIX_FMT_YUV420P
                && frame.format != ffi::AVPixelFormat_AV_PIX_FMT_YUVJ420P
            {
                return Err(format!("unsupported pixel format {}", frame.format));
            }
            let (w, h) = (frame.width, frame.height);
            if w <= 0 || h <= 0 {
                return Err("decoder returned an empty frame".into());
            }
            let picture = Picture {
                size: VideoSize::new(w as u32, h as u32),
                full_range,
                bt709,
                nv12,
            };
            out.clear();
            let (cw, ch) = picture.chroma();
            let planes = if nv12 {
                [(w as usize, h as usize), (cw * 2, ch), (0, 0)]
            } else {
                [(w as usize, h as usize), (cw, ch), (cw, ch)]
            };
            for (plane, (width, height)) in planes.into_iter().enumerate() {
                if width == 0 {
                    continue;
                }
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

/// Attaches a VAAPI device to the decoder if there is one. BREADPAIR_HWDEC=0
/// keeps it in software.
unsafe fn use_vaapi(ctx: *mut ffi::AVCodecContext) {
    if std::env::var("BREADPAIR_HWDEC").as_deref() == Ok("0") {
        return;
    }
    unsafe {
        let mut device = ptr::null_mut();
        let r = ffi::av_hwdevice_ctx_create(
            &mut device,
            ffi::AVHWDeviceType_AV_HWDEVICE_TYPE_VAAPI,
            ptr::null(),
            ptr::null_mut(),
            0,
        );
        if r < 0 {
            eprintln!("warning: no VAAPI device ({r}); decoding in software");
            return;
        }
        // The decoder takes over this reference.
        (*ctx).hw_device_ctx = device;
        (*ctx).get_format = Some(pick_format);
    }
}

/// FFmpeg offers the formats it can produce, best first. If VAAPI cannot take
/// the stream it asks again without it, which lands on a software format.
unsafe extern "C" fn pick_format(
    _ctx: *mut ffi::AVCodecContext,
    offered: *const ffi::AVPixelFormat,
) -> ffi::AVPixelFormat {
    let mut software = ffi::AVPixelFormat_AV_PIX_FMT_NONE;
    let mut at = offered;
    unsafe {
        while *at != ffi::AVPixelFormat_AV_PIX_FMT_NONE {
            if *at == ffi::AVPixelFormat_AV_PIX_FMT_VAAPI {
                eprintln!("info: decoding video on the GPU");
                return *at;
            }
            if *at == ffi::AVPixelFormat_AV_PIX_FMT_YUV420P
                || *at == ffi::AVPixelFormat_AV_PIX_FMT_YUVJ420P
            {
                software = *at;
            }
            at = at.add(1);
        }
    }
    eprintln!("info: decoding video in software");
    software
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
            if !self.copy.is_null() {
                let mut c = self.copy;
                ffi::av_frame_free(&mut c);
            }
            if !self.ctx.is_null() {
                let mut c = self.ctx;
                ffi::avcodec_free_context(&mut c);
            }
        }
    }
}
