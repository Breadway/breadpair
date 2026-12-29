//! The Slint loading view, rendered in software into an RGBA buffer.

use std::{
    cell::RefCell,
    rc::Rc,
    time::{Duration, Instant},
};

use slint::{
    PlatformError,
    platform::{
        Platform, WindowAdapter,
        software_renderer::{
            MinimalSoftwareWindow, PremultipliedRgbaColor, RepaintBufferType, SoftwareRenderer,
        },
    },
};

slint::include_modules!();

thread_local! {
    static MADE: RefCell<Option<Rc<MinimalSoftwareWindow>>> = const { RefCell::new(None) };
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

pub struct Loader {
    ui: Loading,
    window: Rc<MinimalSoftwareWindow>,
    buffer: Vec<u8>,
    started: Instant,
}

impl Loader {
    pub fn new() -> Option<Self> {
        if slint::platform::set_platform(Box::new(Shared)).is_err() {
            return None;
        }
        let ui = Loading::new().ok()?;
        let window = MADE.with(|m| m.borrow_mut().take())?;
        Some(Self {
            ui,
            window,
            buffer: Vec::new(),
            started: Instant::now(),
        })
    }

    /// Applies one "verb argument" line from the control fifo.
    pub fn command(&mut self, line: &str) {
        let (verb, arg) = line.split_once(' ').unwrap_or((line, ""));
        match verb {
            "status" => self.ui.set_status(arg.into()),
            "error" => self.ui.set_error(arg.into()),
            "step" => {
                if let Ok(n) = arg.parse() {
                    self.ui.set_step(n);
                }
            }
            "theme" => {
                let mut colors = arg.split(' ').filter_map(color);
                if let (Some(bg), Some(fg), Some(accent)) =
                    (colors.next(), colors.next(), colors.next())
                {
                    self.ui.set_bg(bg);
                    self.ui.set_fg(fg);
                    self.ui.set_accent(accent);
                }
            }
            _ => {}
        }
    }

    /// Renders the loading view and returns RGBA bytes, width * height * 4.
    pub fn render(&mut self, width: u32, height: u32) -> &[u8] {
        if width == 0 || height == 0 {
            return &[];
        }
        self.ui.set_time(self.started.elapsed().as_secs_f32());
        self.window
            .set_size(slint::PhysicalSize::new(width, height));
        self.window.request_redraw();
        self.window
            .draw_if_needed(|renderer| draw(renderer, &mut self.buffer, width, height));
        let len = (width as usize) * (height as usize) * 4;
        if self.buffer.len() < len {
            return &[];
        }
        &self.buffer[..len]
    }
}

fn color(hex: &str) -> Option<slint::Color> {
    let hex = hex.strip_prefix('#').filter(|h| h.len() == 6)?;
    let n = u32::from_str_radix(hex, 16).ok()?;
    Some(slint::Color::from_rgb_u8(
        (n >> 16) as u8,
        (n >> 8) as u8,
        n as u8,
    ))
}

fn draw(renderer: &SoftwareRenderer, buffer: &mut Vec<u8>, width: u32, height: u32) {
    let len = (width as usize) * (height as usize) * 4;
    buffer.resize(len, 0);
    buffer.fill(0);
    let (_, pixels, _) = unsafe { buffer.align_to_mut::<PremultipliedRgbaColor>() };
    renderer.render(
        &mut pixels[..(width as usize) * (height as usize)],
        width as usize,
    );
}
