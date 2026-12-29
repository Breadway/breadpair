//! Opus audio decoding and playback through an SDL3 audio stream.

use std::{ffi::c_void, ptr};

use crate::ffi;

const SAMPLE_RATE: i32 = 48000;
const CHANNELS: i32 = 2;
// A quarter of a second. More than this queued means playback has fallen behind.
const MAX_QUEUED: i32 = SAMPLE_RATE * CHANNELS * 2 / 4;

pub struct AudioSink {
    stream: *mut ffi::SDL_AudioStream,
}

unsafe impl Send for AudioSink {}
unsafe impl Sync for AudioSink {}

impl AudioSink {
    pub fn open() -> Option<Self> {
        unsafe {
            let spec = ffi::SDL_AudioSpec {
                format: ffi::SDL_AudioFormat_SDL_AUDIO_S16LE,
                channels: CHANNELS,
                freq: SAMPLE_RATE,
            };
            let stream = ffi::SDL_OpenAudioDeviceStream(
                u32::MAX, // SDL_AUDIO_DEVICE_DEFAULT_PLAYBACK
                &spec,
                None,
                ptr::null_mut(),
            );
            if stream.is_null() {
                log_sdl("could not open the audio device");
                return None;
            }
            if !ffi::SDL_ResumeAudioStreamDevice(stream) {
                log_sdl("could not start audio playback");
                ffi::SDL_DestroyAudioStream(stream);
                return None;
            }
            Some(Self { stream })
        }
    }

    fn push_pcm(&self, data: &[u8]) {
        if data.is_empty() {
            return;
        }
        unsafe {
            // Drop old audio if playback falls behind, so latency stays low.
            if ffi::SDL_GetAudioStreamQueued(self.stream) > MAX_QUEUED {
                let _ = ffi::SDL_ClearAudioStream(self.stream);
            }
            let _ = ffi::SDL_PutAudioStreamData(
                self.stream,
                data.as_ptr() as *const c_void,
                data.len() as i32,
            );
        }
    }
}

impl Drop for AudioSink {
    fn drop(&mut self) {
        unsafe {
            ffi::SDL_DestroyAudioStream(self.stream);
        }
    }
}

fn log_sdl(what: &str) {
    unsafe {
        let p = ffi::SDL_GetError();
        if p.is_null() {
            eprintln!("warning: audio: {what}");
        } else {
            let msg = std::ffi::CStr::from_ptr(p).to_string_lossy();
            eprintln!("warning: audio: {what}: {msg}");
        }
    }
}

pub struct AudioDecoder {
    ctx: *mut ffi::AVCodecContext,
    frame: *mut ffi::AVFrame,
    packet: *mut ffi::AVPacket,
    swr: *mut ffi::SwrContext,
    in_format: ffi::AVSampleFormat,
    out: Vec<u8>,
    out_i16: Vec<i16>,
}

unsafe impl Send for AudioDecoder {}

impl AudioDecoder {
    pub fn new() -> Result<Self, String> {
        unsafe {
            let codec = ffi::avcodec_find_decoder(ffi::AVCodecID_AV_CODEC_ID_OPUS);
            if codec.is_null() {
                return Err("FFmpeg has no Opus decoder".into());
            }
            let ctx = ffi::avcodec_alloc_context3(codec);
            if ctx.is_null() {
                return Err("could not allocate the audio decoder".into());
            }
            let params = ffi::avcodec_parameters_alloc();
            if params.is_null() {
                let mut c = ctx;
                ffi::avcodec_free_context(&mut c);
                return Err("could not allocate audio parameters".into());
            }
            (*params).codec_type = ffi::AVMediaType_AVMEDIA_TYPE_AUDIO;
            (*params).codec_id = ffi::AVCodecID_AV_CODEC_ID_OPUS;
            (*params).sample_rate = SAMPLE_RATE;
            ffi::av_channel_layout_default(&mut (*params).ch_layout, CHANNELS);
            let r = ffi::avcodec_parameters_to_context(ctx, params);
            let mut params = params;
            ffi::avcodec_parameters_free(&mut params);
            if r < 0 {
                let mut c = ctx;
                ffi::avcodec_free_context(&mut c);
                return Err(format!("could not set audio codec parameters: {r}"));
            }
            let r = ffi::avcodec_open2(ctx, codec, ptr::null_mut());
            if r < 0 {
                let mut c = ctx;
                ffi::avcodec_free_context(&mut c);
                return Err(format!("could not open the Opus decoder: {r}"));
            }
            let frame = ffi::av_frame_alloc();
            let packet = ffi::av_packet_alloc();
            if frame.is_null() || packet.is_null() {
                let mut c = ctx;
                ffi::avcodec_free_context(&mut c);
                if !frame.is_null() {
                    let mut f = frame;
                    ffi::av_frame_free(&mut f);
                }
                if !packet.is_null() {
                    let mut p = packet;
                    ffi::av_packet_free(&mut p);
                }
                return Err("could not allocate audio buffers".into());
            }
            Ok(Self {
                ctx,
                frame,
                packet,
                swr: ptr::null_mut(),
                in_format: -1,
                out: Vec::new(),
                out_i16: Vec::new(),
            })
        }
    }

    pub fn decode(&mut self, payload: &[u8], sink: &AudioSink) -> Result<(), String> {
        if payload.is_empty() {
            return Ok(());
        }
        unsafe {
            let mut ret = ffi::av_new_packet(self.packet, payload.len() as i32);
            if ret < 0 {
                return Err(format!("could not allocate an audio packet: {ret}"));
            }
            ptr::copy_nonoverlapping(payload.as_ptr(), (*self.packet).data, payload.len());
            (*self.packet).pts = 0;
            ret = ffi::avcodec_send_packet(self.ctx, self.packet);
            ffi::av_packet_unref(self.packet);
            if ret < 0 && ret != ffi::EAGAIN {
                return Err(format!("could not send an audio packet: {ret}"));
            }
            loop {
                let r = ffi::avcodec_receive_frame(self.ctx, self.frame);
                if r == ffi::EAGAIN || r == ffi::EOF {
                    break;
                }
                if r < 0 {
                    return Err(format!("could not receive audio: {r}"));
                }
                self.convert_frame()?;
                if !self.out.is_empty() {
                    sink.push_pcm(&self.out);
                }
                ffi::av_frame_unref(self.frame);
            }
        }
        Ok(())
    }

    unsafe fn convert_frame(&mut self) -> Result<(), String> {
        unsafe {
            let fmt = (*self.frame).format;
            if self.swr.is_null() || self.in_format != fmt {
                if !self.swr.is_null() {
                    ffi::swr_free(&mut self.swr);
                }
                let mut in_ch = ffi::AVChannelLayout::default();
                ffi::av_channel_layout_default(&mut in_ch, CHANNELS);
                let mut out_ch = ffi::AVChannelLayout::default();
                ffi::av_channel_layout_default(&mut out_ch, CHANNELS);
                let r = ffi::swr_alloc_set_opts2(
                    &mut self.swr,
                    &out_ch,
                    ffi::AVSampleFormat_AV_SAMPLE_FMT_S16,
                    SAMPLE_RATE,
                    &in_ch,
                    fmt,
                    SAMPLE_RATE,
                    0,
                    ptr::null_mut(),
                );
                ffi::av_channel_layout_uninit(&mut in_ch);
                ffi::av_channel_layout_uninit(&mut out_ch);
                if r < 0 || self.swr.is_null() {
                    self.swr = ptr::null_mut();
                    return Err(format!("could not create the audio resampler: {r}"));
                }
                let r = ffi::swr_init(self.swr);
                if r < 0 {
                    ffi::swr_free(&mut self.swr);
                    return Err(format!("could not start the audio resampler: {r}"));
                }
                self.in_format = fmt;
            }
            let samples = (*self.frame).nb_samples.max(0);
            if samples == 0 {
                self.out.clear();
                return Ok(());
            }
            let cap = (samples + 256) * CHANNELS;
            self.out_i16.resize(cap as usize, 0);
            let out_ptr = self.out_i16.as_mut_ptr() as *mut u8;
            let converted = ffi::swr_convert(
                self.swr,
                &out_ptr,
                cap,
                (*self.frame).extended_data as *const *const u8,
                samples,
            );
            if converted < 0 {
                return Err(format!("could not resample audio: {converted}"));
            }
            let len = (converted as usize) * (CHANNELS as usize) * 2;
            self.out.clear();
            self.out.extend_from_slice(std::slice::from_raw_parts(
                self.out_i16.as_ptr() as *const u8,
                len,
            ));
            Ok(())
        }
    }
}

impl Drop for AudioDecoder {
    fn drop(&mut self) {
        unsafe {
            if !self.swr.is_null() {
                ffi::swr_free(&mut self.swr);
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
