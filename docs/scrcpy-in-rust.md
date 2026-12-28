# Notes on rewriting scrcpy in Rust

Peek done against scrcpy 5.1 (about 16k lines of C in `app/`), which is what the
phone panel drives today.

## What scrcpy actually is

- **The server stays.** `scrcpy-server` is an Android Java process pushed over
  adb. It owns MediaCodec video/audio encoding, input injection and clipboard.
  A rewrite in Rust would still push and speak to this server unless we also
  write an Android encoder/injector, which is a separate project.
- **The client is the big part.** It runs adb (push, reverse tunnel), negotiates
  the socket protocol, demuxes packets, decodes with libavcodec/VA-API, renders
  through SDL3, handles audio, mouse/keyboard/controller input, clipboard sync,
  recording, V4L2 and OTG.
- **Dependencies.** The client links libavformat/libavcodec/libavutil,
  libswresample, SDL3 and optionally VAAPI, libusb, libdrm. In Rust those map to
  `ffmpeg-next`/`libav` bindings, `sdl3` or `winit` + `wgpu`, plus adb/UTF-8
  socket handling. The hardware decode path is the fiddly bit, not the protocol.

## What is worth taking from a rewrite

1. **One window for loading and video.** We already did this with a much
   smaller change: `panel/scrcpy/` adds a loader to scrcpy that creates the
   SDL window immediately, draws a Slint software-rendered screen into its
   renderer, waits for the adb serial on a fifo, then reuses the same SDL
   window and renderer for the video stream.
2. **A real native client would let us do input, clipboard and notifications
   in one UI.** Turning the mirrored phone into a first-class Slint surface
   would need a video item in Slint/our renderer (wgpu texture import from
   VAAPI or a CPU frame path). That is a larger feature than the current panel
   needs.
3. **The server protocol is simple enough to read** (video demuxer + control
   socket), but the decoder and input layers are where the time goes.

## Recommendation

Keep the upstream C client for now, carry the small patch in `panel/scrcpy/`
and the Slint loading library in `panel/`. A Rust client is a plausible
future project if we want the phone view embedded in Knead/Slint without SDL,
or a tighter input/clipboard integration. Estimate: weeks for parity, with
VAAPI decode and Wayland input as the risky parts; the Android server is
reused.
