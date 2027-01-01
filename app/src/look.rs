//! The theme: Knead's when it is there, then the wallpaper, then the defaults.

use serde_json::Value;
use slint::{ComponentHandle, Timer};

use crate::{PhoneWindow, Theme};

fn from_knead(window: &PhoneWindow, all: &Value) {
    bread_ui::apply_knead!(window.global::<Theme>(), all);
}

fn from_wallpaper(window: &PhoneWindow, all: &Value) {
    bread_ui::apply_wallpaper!(window.global::<Theme>(), all);
}

pub fn follow(window: &PhoneWindow) -> Option<Timer> {
    let knead = window.as_weak();
    let wallpaper = window.as_weak();
    bread_ui::follow!(
        move |all| {
            let weak = knead.clone();
            let _ = weak.upgrade_in_event_loop(move |window| from_knead(&window, &all));
        },
        move |all| {
            if let Some(window) = wallpaper.upgrade() {
                from_wallpaper(&window, &all);
            }
        }
    )
}
