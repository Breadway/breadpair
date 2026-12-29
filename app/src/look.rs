//! The theme: Knead's when it is there, so that the window matches the desktop.

use std::{
    env,
    io::{BufRead, BufReader, Write},
    os::unix::net::UnixStream,
    path::PathBuf,
};

use serde_json::Value;
use slint::{Color, ComponentHandle};

use crate::{PhoneWindow, Theme};

fn colour(value: &Value) -> Option<Color> {
    let text = value.as_str()?;
    if let Some(hex) = text.strip_prefix("rgba(").and_then(|t| t.strip_suffix(')')) {
        let [r, g, b, a] = u32::from_str_radix(hex, 16).ok()?.to_be_bytes();
        return Some(Color::from_argb_u8(a, r, g, b));
    }
    let hex = text.strip_prefix('#').filter(|h| h.len() == 6)?;
    let [_, r, g, b] = u32::from_str_radix(hex, 16).ok()?.to_be_bytes();
    Some(Color::from_rgb_u8(r, g, b))
}

fn apply(window: &PhoneWindow, all: &Value) {
    let theme = window.global::<Theme>();
    macro_rules! take {
        ($read:expr; $($name:literal $set:ident,)*) => {
            $(if let Some(value) = $read(&all[$name]) { theme.$set(value); })*
        };
    }
    take! { colour;
        "panel_colour" set_bg, "text_colour" set_fg, "active_border" set_accent,
        "on_accent" set_on, "raise" set_raise, "raise2" set_raise2, "mute" set_mute,
        "red" set_red, "amber" set_amber, "green" set_green,
    }
    take! { |v: &Value| v.as_f64().map(|n| n as f32);
        "radius_control" set_radius_control, "radius_card" set_radius_card,
    }
    if let Some(font) = all["font"].as_str() {
        theme.set_font(font.into());
    }
}

fn socket() -> Option<PathBuf> {
    if let Some(path) = env::var_os("KNEAD_SOCKET") {
        return Some(path.into());
    }
    let mut name = std::ffi::OsString::from("knead-");
    name.push(env::var_os("WAYLAND_DISPLAY")?);
    name.push(".sock");
    Some(PathBuf::from(env::var_os("XDG_RUNTIME_DIR")?).join(name))
}

/// Follow Knead for as long as it runs. Without it the built in look stays.
pub fn follow(window: &PhoneWindow) {
    let Some(mut stream) = socket().and_then(|p| UnixStream::connect(p).ok()) else {
        return;
    };
    // The answer to the first is the settings, and later ones come by themselves.
    if stream
        .write_all(b"{\"request\":\"settings\"}\n{\"request\":\"subscribe\"}\n")
        .is_err()
    {
        return;
    }
    let window = window.as_weak();
    std::thread::spawn(move || {
        for (n, line) in BufReader::new(stream).lines().enumerate() {
            let Some(mut said) = line
                .ok()
                .and_then(|l| serde_json::from_str::<Value>(&l).ok())
            else {
                return;
            };
            if n == 0 || said["event"] == "settings" {
                let data = said["data"].take();
                let told = window.upgrade_in_event_loop(move |w| apply(&w, &data));
                if told.is_err() {
                    return;
                }
            }
        }
    });
}
