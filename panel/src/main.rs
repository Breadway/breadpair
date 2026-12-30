mod audio;
mod client;
mod control;
mod ffi;
mod input;
mod loader;
mod video;

use std::{
    env,
    ffi::{CString, c_int, c_void},
    fs::File,
    io::{ErrorKind, Read},
    os::unix::fs::OpenOptionsExt,
    ptr,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};

use audio::AudioSink;
use input::Input;
use video::Picture;

static STOP: AtomicBool = AtomicBool::new(false);

extern "C" fn on_signal(_sig: c_int) {
    STOP.store(true, Ordering::SeqCst);
}

unsafe extern "C" {
    fn signal(sig: c_int, handler: extern "C" fn(c_int)) -> usize;
}

const SDL_WINDOW_HIDDEN: u64 = 0x8;
const SDL_WINDOW_RESIZABLE: u64 = 0x20;
const SDL_WINDOW_HIGH_PIXEL_DENSITY: u64 = 0x2000;

struct Fifo {
    file: File,
    pending: Vec<u8>,
    serial: Option<String>,
    show: bool,
}

impl Fifo {
    fn open(path: &str) -> Result<Self, String> {
        let file = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .custom_flags(0x800) // O_NONBLOCK
            .open(path)
            .map_err(|e| format!("open control fifo {path}: {e}"))?;
        Ok(Self {
            file,
            pending: Vec::new(),
            serial: None,
            show: false,
        })
    }

    fn poll(&mut self, loader: &mut loader::Loader) {
        let mut buf = [0u8; 1024];
        loop {
            match self.file.read(&mut buf) {
                Ok(0) => break,
                Ok(n) => self.pending.extend_from_slice(&buf[..n]),
                Err(e)
                    if e.kind() == ErrorKind::WouldBlock || e.kind() == ErrorKind::Interrupted =>
                {
                    break;
                }
                Err(_) => break,
            }
        }
        while let Some(pos) = self.pending.iter().position(|&b| b == b'\n') {
            let line = String::from_utf8_lossy(&self.pending[..pos])
                .trim()
                .to_string();
            self.pending.drain(..=pos);
            if line.is_empty() {
                continue;
            }
            if let Some(serial) = line.strip_prefix("serial ") {
                if !serial.is_empty() && self.serial.is_none() {
                    self.serial = Some(serial.to_string());
                }
            } else if line == "show" {
                self.show = true;
            } else {
                loader.command(&line);
            }
        }
    }
}

struct Args {
    title: String,
    stay_awake: bool,
    keep_active: bool,
    turn_screen_off: bool,
    audio: bool,
}

fn parse_args() -> Args {
    let mut args = Args {
        title: "Phone".into(),
        stay_awake: false,
        keep_active: false,
        turn_screen_off: false,
        audio: true,
    };
    for arg in env::args().skip(1) {
        match arg.as_str() {
            "--stay-awake" => args.stay_awake = true,
            "--keep-active" => args.keep_active = true,
            "--turn-screen-off" => args.turn_screen_off = true,
            "--no-audio" => args.audio = false,
            _ => {
                if let Some(v) = arg.strip_prefix("--window-title=") {
                    args.title = v.to_string();
                }
            }
        }
    }
    args
}

fn server_path() -> String {
    env::var("SCRCPY_SERVER_PATH").unwrap_or_else(|_| "/usr/share/scrcpy/scrcpy-server".into())
}

fn sdl_error() -> String {
    unsafe {
        let p = ffi::SDL_GetError();
        if p.is_null() {
            "unknown SDL error".into()
        } else {
            std::ffi::CStr::from_ptr(p).to_string_lossy().into_owned()
        }
    }
}

/// A streaming YUV texture in the frame's own colour space.
unsafe fn video_texture(
    renderer: *mut ffi::SDL_Renderer,
    picture: Picture,
) -> *mut ffi::SDL_Texture {
    let colorspace = match (picture.bt709, picture.full_range) {
        (false, false) => ffi::SDL_Colorspace_SDL_COLORSPACE_BT601_LIMITED,
        (false, true) => ffi::SDL_Colorspace_SDL_COLORSPACE_BT601_FULL,
        (true, false) => ffi::SDL_Colorspace_SDL_COLORSPACE_BT709_LIMITED,
        (true, true) => ffi::SDL_Colorspace_SDL_COLORSPACE_BT709_FULL,
    };
    unsafe {
        let props = ffi::SDL_CreateProperties();
        let set = |name: &std::ffi::CStr, value: i64| {
            ffi::SDL_SetNumberProperty(props, name.as_ptr(), value);
        };
        set(c"SDL.texture.create.colorspace", colorspace as i64);
        let format = if picture.nv12 {
            ffi::SDL_PixelFormat_SDL_PIXELFORMAT_NV12
        } else {
            ffi::SDL_PixelFormat_SDL_PIXELFORMAT_IYUV
        };
        set(c"SDL.texture.create.format", format as i64);
        set(
            c"SDL.texture.create.access",
            ffi::SDL_TextureAccess_SDL_TEXTUREACCESS_STREAMING as i64,
        );
        set(c"SDL.texture.create.width", picture.size.width as i64);
        set(c"SDL.texture.create.height", picture.size.height as i64);
        let texture = ffi::SDL_CreateTextureWithProperties(renderer, props);
        ffi::SDL_DestroyProperties(props);
        if !texture.is_null() {
            ffi::SDL_SetTextureScaleMode(texture, ffi::SDL_ScaleMode_SDL_SCALEMODE_LINEAR);
        }
        texture
    }
}

/// Let breadd know of a panic, so that the user can report it. The message stays
/// out of it, since it can quote what the user has open.
fn report_panics() {
    use bread_utils::bug::panic::{Config, configure};
    configure(Config {
        app: "pair".into(),
        version: Some(env!("CARGO_PKG_VERSION").into()),
        socket: bread_shared::resolve_socket_path(),
        include_message: false,
    });
}

fn main() {
    report_panics();
    unsafe {
        signal(2, on_signal); // SIGINT
        signal(15, on_signal); // SIGTERM
    }
    let code = match run() {
        Ok(code) => code,
        Err(e) => {
            eprintln!("ERROR: {e}");
            1
        }
    };
    std::process::exit(code);
}

fn run() -> Result<i32, String> {
    let args = parse_args();
    let fifo_path =
        env::var("BREADPAIR_CONTROL").map_err(|_| "BREADPAIR_CONTROL is not set".to_string())?;
    let mut fifo = Fifo::open(&fifo_path)?;

    unsafe {
        if !ffi::SDL_InitSubSystem(ffi::SDL_INIT_VIDEO) {
            return Err(format!("SDL video: {}", sdl_error()));
        }
        ffi::SDL_SetHint(c"SDL_APP_ID".as_ptr(), c"breadpair-phone".as_ptr());
    }

    let mut audio_sink: Option<Arc<AudioSink>> = None;
    if args.audio {
        let inited = unsafe { ffi::SDL_InitSubSystem(ffi::SDL_INIT_AUDIO) };
        if inited {
            audio_sink = AudioSink::open().map(Arc::new);
        } else {
            eprintln!("warning: audio: {}", sdl_error());
        }
    }

    let title =
        CString::new(args.title.as_str()).unwrap_or_else(|_| CString::new("Phone").unwrap());
    let flags = SDL_WINDOW_HIDDEN | SDL_WINDOW_RESIZABLE | SDL_WINDOW_HIGH_PIXEL_DENSITY;
    let window = unsafe { ffi::SDL_CreateWindow(title.as_ptr(), 540, 1100, flags) };
    if window.is_null() {
        return Err(format!("create window: {}", sdl_error()));
    }
    let renderer = unsafe { ffi::SDL_CreateRenderer(window, ptr::null()) };
    if renderer.is_null() {
        unsafe { ffi::SDL_DestroyWindow(window) };
        return Err(format!("create renderer: {}", sdl_error()));
    }

    let mut loader =
        loader::Loader::new().ok_or_else(|| "could not start the loading view".to_string())?;
    unsafe {
        ffi::SDL_ShowWindow(window);
        ffi::SDL_StartTextInput(window);
    }

    let (shared, recycle) = client::make_shared();
    let mut recycle = Some(recycle);
    let mut client_handle: Option<JoinHandle<()>> = None;
    let mut input = Input::new();

    let mut loader_tex: *mut ffi::SDL_Texture = ptr::null_mut();
    let mut loader_tex_size = (0u32, 0u32);
    let mut video_tex: *mut ffi::SDL_Texture = ptr::null_mut();
    let mut picture: Option<Picture> = None;
    let mut have_frame = false;
    let mut video_visible = false;
    let mut turn_screen_off_sent = false;
    let mut last_loader_draw: Option<Instant> = None;
    let mut redraw = true;
    let mut quit = false;
    let mut exit_code = 0;

    while !quit {
        if STOP.load(Ordering::SeqCst) {
            break;
        }
        if shared.error.lock().unwrap().is_some() {
            exit_code = 1;
            break;
        }

        fifo.poll(&mut loader);
        if client_handle.is_none()
            && let Some(serial) = fifo.serial.clone()
        {
            let opts = client::Options {
                serial,
                server_path: server_path(),
                keep_active: args.keep_active,
                audio: audio_sink.is_some(),
                stay_awake: args.stay_awake,
            };
            client_handle = Some(client::start(
                opts,
                shared.clone(),
                recycle.take().unwrap(),
                audio_sink.clone(),
            ));
        }

        // Take any newly decoded video frame and upload it to a texture.
        let new_frame = shared.video.lock().unwrap().take();
        if let Some(frame) = new_frame {
            unsafe {
                if video_tex.is_null() || picture != Some(frame.picture) {
                    if !video_tex.is_null() {
                        ffi::SDL_DestroyTexture(video_tex);
                    }
                    video_tex = video_texture(renderer, frame.picture);
                    picture = Some(frame.picture);
                }
                if !video_tex.is_null() {
                    let width = frame.picture.size.width as usize;
                    let (cw, ch) = frame.picture.chroma();
                    let (y, chroma) = frame
                        .planes
                        .split_at(width * frame.picture.size.height as usize);
                    if frame.picture.nv12 {
                        let _ = ffi::SDL_UpdateNVTexture(
                            video_tex,
                            ptr::null(),
                            y.as_ptr(),
                            width as c_int,
                            chroma.as_ptr(),
                            (cw * 2) as c_int,
                        );
                    } else {
                        let (u, v) = chroma.split_at(cw * ch);
                        let _ = ffi::SDL_UpdateYUVTexture(
                            video_tex,
                            ptr::null(),
                            y.as_ptr(),
                            width as c_int,
                            u.as_ptr(),
                            cw as c_int,
                            v.as_ptr(),
                            cw as c_int,
                        );
                    }
                    have_frame = true;
                    redraw = true;
                }
            }
            shared.return_buffer(frame.planes);
        }
        let next_video_visible = fifo.show && have_frame && !video_tex.is_null();
        if next_video_visible != video_visible {
            video_visible = next_video_visible;
            redraw = true;
        }
        if video_visible && args.turn_screen_off && !turn_screen_off_sent {
            shared.send_control(&control::set_display_power(false));
            turn_screen_off_sent = true;
        }

        // Device clipboard messages become the desktop clipboard.
        let texts: Vec<String> = {
            let mut guard = shared.clipboard.lock().unwrap();
            std::mem::take(&mut *guard)
        };
        for text in texts {
            if let Ok(c) = CString::new(text) {
                unsafe {
                    ffi::SDL_SetClipboardText(c.as_ptr());
                }
            }
        }

        // SDL events.
        let mut event: ffi::SDL_Event = unsafe { std::mem::zeroed() };
        loop {
            let got = unsafe { ffi::SDL_PollEvent(&mut event) };
            if !got {
                break;
            }
            let kind = unsafe { event.type_ };
            match kind {
                ffi::SDL_EventType_SDL_EVENT_QUIT
                | ffi::SDL_EventType_SDL_EVENT_WINDOW_CLOSE_REQUESTED => {
                    quit = true;
                    break;
                }
                ffi::SDL_EventType_SDL_EVENT_WINDOW_RESIZED
                | ffi::SDL_EventType_SDL_EVENT_WINDOW_PIXEL_SIZE_CHANGED
                | ffi::SDL_EventType_SDL_EVENT_WINDOW_EXPOSED => {
                    redraw = true;
                }
                _ => {
                    if video_visible && input.handle_event(&event, &shared) {
                        quit = true;
                        break;
                    }
                }
            }
        }
        if quit {
            break;
        }

        let mut lw = 0i32;
        let mut lh = 0i32;
        let mut pw = 0i32;
        let mut ph = 0i32;
        unsafe {
            ffi::SDL_GetWindowSize(window, &mut lw, &mut lh);
            ffi::SDL_GetWindowSizeInPixels(window, &mut pw, &mut ph);
        }
        let logical_size = (lw.max(1), lh.max(1));
        let pixel_size = (pw.max(1) as u32, ph.max(1) as u32);
        let video_size = picture.map(|p| p.size);
        input.set_layout(pixel_size, logical_size, video_size);

        if video_visible {
            if redraw && let (Some(size), false) = (video_size, video_tex.is_null()) {
                let (ox, oy, dw, dh) = input::video_rect(pixel_size, size);
                let dst = ffi::SDL_FRect {
                    x: ox,
                    y: oy,
                    w: dw,
                    h: dh,
                };
                unsafe {
                    ffi::SDL_SetRenderDrawColor(renderer, 11, 17, 20, 255);
                    ffi::SDL_RenderClear(renderer);
                    let _ = ffi::SDL_RenderTexture(renderer, video_tex, ptr::null(), &dst);
                    ffi::SDL_RenderPresent(renderer);
                }
                redraw = false;
            }
        } else {
            let due = last_loader_draw.is_none_or(|t| t.elapsed() >= Duration::from_millis(33));
            if redraw || due {
                let pixels = loader.render(pixel_size.0, pixel_size.1);
                if !pixels.is_empty() {
                    unsafe {
                        if loader_tex.is_null() || loader_tex_size != pixel_size {
                            if !loader_tex.is_null() {
                                ffi::SDL_DestroyTexture(loader_tex);
                            }
                            loader_tex = ffi::SDL_CreateTexture(
                                renderer,
                                ffi::SDL_PixelFormat_SDL_PIXELFORMAT_RGBA32,
                                ffi::SDL_TextureAccess_SDL_TEXTUREACCESS_STREAMING,
                                pixel_size.0 as i32,
                                pixel_size.1 as i32,
                            );
                            loader_tex_size = pixel_size;
                        }
                        if !loader_tex.is_null() {
                            let _ = ffi::SDL_UpdateTexture(
                                loader_tex,
                                ptr::null(),
                                pixels.as_ptr() as *const c_void,
                                (pixel_size.0 * 4) as i32,
                            );
                            ffi::SDL_SetRenderDrawColor(renderer, 11, 17, 20, 255);
                            ffi::SDL_RenderClear(renderer);
                            let _ = ffi::SDL_RenderTexture(
                                renderer,
                                loader_tex,
                                ptr::null(),
                                ptr::null(),
                            );
                            ffi::SDL_RenderPresent(renderer);
                        }
                    }
                    last_loader_draw = Some(Instant::now());
                    redraw = false;
                }
            }
        }
        std::thread::sleep(Duration::from_millis(if video_visible { 4 } else { 8 }));
    }

    shared.stop.store(true, Ordering::SeqCst);
    // Closing should look instant even while adb is being torn down.
    unsafe { ffi::SDL_HideWindow(window) };
    if let Some(handle) = client_handle.take() {
        let _ = handle.join();
    }
    drop(audio_sink);
    unsafe {
        if !loader_tex.is_null() {
            ffi::SDL_DestroyTexture(loader_tex);
        }
        if !video_tex.is_null() {
            ffi::SDL_DestroyTexture(video_tex);
        }
        ffi::SDL_DestroyRenderer(renderer);
        ffi::SDL_DestroyWindow(window);
        ffi::SDL_Quit();
    }
    Ok(exit_code)
}
