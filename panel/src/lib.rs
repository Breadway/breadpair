//! The Slint loading view for breadpair, drawn into scrcpy's own window.
//! C calls the exported functions; pixels are premultiplied RGBA.

use std::{
    cell::RefCell,
    ffi::CStr,
    os::raw::{c_char, c_int},
    rc::Rc,
    time::{Duration, Instant},
};

use slint::{
    PlatformError,
    platform::{
        Platform, WindowAdapter,
        software_renderer::{MinimalSoftwareWindow, PremultipliedRgbaColor, RepaintBufferType, SoftwareRenderer},
    },
};

slint::include_modules!();

thread_local! {
    static MADE: RefCell<Option<Rc<MinimalSoftwareWindow>>> = const { RefCell::new(None) };
    static VIEW: RefCell<Option<View>> = const { RefCell::new(None) };
}

struct Shared;

impl Platform for Shared {
    fn create_window_adapter(&self) -> Result<Rc<dyn WindowAdapter>, PlatformError> {
        let window = MinimalSoftwareWindow::new(RepaintBufferType::NewBuffer);
        MADE.set(Some(window.clone()));
        Ok(window)
    }
    fn cursor_flash_cycle(&self) -> Duration {
        Duration::ZERO
    }
}

struct View {
    ui: Loading,
    window: Rc<MinimalSoftwareWindow>,
    buffer: Vec<u8>,
    started: Instant,
}

#[unsafe(no_mangle)]
pub extern "C" fn bp_panel_new() -> c_int {
    let first = VIEW.with(|v| v.borrow().is_none());
    if first && slint::platform::set_platform(Box::new(Shared)).is_err() {
        return 0;
    }
    let made = Loading::new();
    let Ok(ui) = made else { return 0 };
    let Some(window) = MADE.with(|m| m.borrow_mut().take()) else {
        return 0;
    };
    VIEW.with(|v| {
        *v.borrow_mut() = Some(View {
            ui,
            window,
            buffer: Vec::new(),
            started: Instant::now(),
        })
    });
    1
}

#[unsafe(no_mangle)]
pub extern "C" fn bp_panel_free() {
    VIEW.with(|v| v.borrow_mut().take());
}

/// Applies one "verb argument" line from the fifo.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn bp_panel_command(line: *const c_char) {
    if line.is_null() {
        return;
    }
    let Ok(line) = unsafe { CStr::from_ptr(line) }.to_str() else {
        return;
    };
    let (verb, arg) = line.split_once(' ').unwrap_or((line, ""));
    VIEW.with(|v| {
        let slot = v.borrow();
        let Some(view) = slot.as_ref() else { return };
        match verb {
            "status" => view.ui.set_status(arg.into()),
            "error" => view.ui.set_error(arg.into()),
            "step" => {
                if let Ok(n) = arg.parse() {
                    view.ui.set_step(n);
                }
            }
            "theme" => {
                let mut colors = arg.split(' ').filter_map(color);
                if let (Some(bg), Some(fg), Some(accent)) = (colors.next(), colors.next(), colors.next()) {
                    view.ui.set_bg(bg);
                    view.ui.set_fg(fg);
                    view.ui.set_accent(accent);
                }
            }
            _ => {}
        }
    });
}

fn color(hex: &str) -> Option<slint::Color> {
    let hex = hex.strip_prefix('#').filter(|h| h.len() == 6)?;
    let n = u32::from_str_radix(hex, 16).ok()?;
    Some(slint::Color::from_rgb_u8((n >> 16) as u8, (n >> 8) as u8, n as u8))
}

/// Renders the loading view at width x height into RGBA bytes. Returns 1 if
/// drawn. The caller supplies a buffer of width * height * 4 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn bp_panel_render(width: u32, height: u32, out: *mut u8) -> c_int {
    if width == 0 || height == 0 || out.is_null() {
        return 0;
    }
    VIEW.with(|v| {
        let mut slot = v.borrow_mut();
        let Some(view) = slot.as_mut() else {
            return 0;
        };
        view.ui.set_time(view.started.elapsed().as_secs_f32());
        view.window.set_size(slint::PhysicalSize::new(width, height));
        view.window.request_redraw();
        view.window.draw_if_needed(|renderer| draw(renderer, &mut view.buffer, width, height));
        let len = (width * height * 4) as usize;
        if view.buffer.len() < len {
            return 0;
        }
        unsafe { std::ptr::copy_nonoverlapping(view.buffer.as_ptr(), out, len) };
        1
    })
}

fn draw(renderer: &SoftwareRenderer, buffer: &mut Vec<u8>, width: u32, height: u32) {
    let len = (width * height * 4) as usize;
    buffer.resize(len, 0);
    buffer.fill(0);
    let (_, pixels, _) = unsafe { buffer.align_to_mut::<PremultipliedRgbaColor>() };
    // align_to_mut may give a shorter slice if len is not a multiple; it is 4-aligned.
    renderer.render(&mut pixels[..(width * height) as usize], width as usize);
}
