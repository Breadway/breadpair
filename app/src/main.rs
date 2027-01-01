//! The Phone app: what the phone is doing, its notifications, which apps pop
//! up on the laptop, and setup.

mod backend;
mod look;

use std::{cell::RefCell, rc::Rc, time::Duration};

use backend::{Level, Message, Notification};
use slint::{ComponentHandle, Model, ModelRc, VecModel};

slint::include_modules!();

/// Runs something slow off the window's thread, then hands the result back.
fn in_background<T: Send + 'static>(
    window: &PhoneWindow,
    work: impl FnOnce() -> T + Send + 'static,
    then: impl FnOnce(&PhoneWindow, T) + Send + 'static,
) {
    let window = window.as_weak();
    std::thread::spawn(move || {
        let result = work();
        let _ = window.upgrade_in_event_loop(move |w| then(&w, result));
    });
}

fn model<T: Clone + 'static>(items: Vec<T>) -> ModelRc<T> {
    ModelRc::new(VecModel::from(items))
}

fn note(n: &Notification) -> Note {
    Note {
        key: n.key.as_str().into(),
        app: n.app.as_str().into(),
        title: n.title.as_str().into(),
        text: n.text.as_str().into(),
        has_open: n.has_open,
        actions: model(
            n.actions
                .iter()
                .map(|a| Action {
                    index: a.i as i32,
                    label: if a.reply {
                        "Reply".into()
                    } else {
                        a.title.as_str().into()
                    },
                    reply: a.reply,
                })
                .collect(),
        ),
    }
}

/// What was last shown, so that rows are only rebuilt when something changed.
#[derive(Default)]
struct Shown {
    notes: Vec<Notification>,
    apps: Vec<(String, String, bool)>,
}

fn refresh(window: &PhoneWindow, shown: &RefCell<Shown>) {
    let theme = window.global::<Theme>();
    let status = backend::status();
    let (battery, state, colour) = match &status {
        None => (
            "-".into(),
            "The phone service is not running",
            theme.get_red(),
        ),
        Some(s) if !s.connected => (
            "-".into(),
            "Not connected over Bluetooth",
            theme.get_amber(),
        ),
        Some(s) => (
            format!("{}%", s.level),
            if s.charging {
                "Connected, charging"
            } else {
                "Connected"
            },
            theme.get_green(),
        ),
    };
    window.set_battery(battery.into());
    window.set_state(state.into());
    window.set_state_colour(colour);
    window.set_panel_open(backend::panel_open());

    let mut shown = shown.borrow_mut();
    if let Some(status) = status
        && status.notifications != shown.notes
    {
        // Newest first.
        window.set_notes(model(status.notifications.iter().rev().map(note).collect()));
        shown.notes = status.notifications;
    }
    let apps = backend::apps();
    // A switch already shows its own change, so only the list itself matters.
    let same = apps.len() == shown.apps.len()
        && apps
            .iter()
            .zip(&shown.apps)
            .all(|(a, b)| a.0 == b.0 && a.1 == b.1);
    if !same || window.get_apps().row_count() != apps.len() {
        window.set_apps(model(
            apps.iter()
                .map(|(package, name, on)| App {
                    package: package.as_str().into(),
                    name: name.as_str().into(),
                    on: *on,
                })
                .collect(),
        ));
        shown.apps = apps;
    }
}

fn check(window: &PhoneWindow) {
    window.set_health("Checking...".into());
    window.set_checks(model(Vec::new()));
    in_background(
        window,
        || backend::run_phone(&["doctor"], ""),
        |window, (_, text)| {
            let checks = backend::parse_doctor(&text);
            let fine = checks.iter().filter(|c| c.level == Level::Ok).count();
            let failed = checks.iter().filter(|c| c.level == Level::Fail).count();
            window.set_health(
                match failed {
                    0 => format!("All {fine} checks passed"),
                    1 => "1 thing needs attention".into(),
                    n => format!("{n} things need attention"),
                }
                .into(),
            );
            window.set_checks(model(
                checks
                    .into_iter()
                    .filter(|c| c.level != Level::Ok)
                    .map(|c| Check {
                        level: if c.level == Level::Fail { 2 } else { 1 },
                        name: c.name.into(),
                        fix: c.fix.into(),
                    })
                    .collect(),
            ));
        },
    );
}

/// Sends something to the phone and shows why if it could not.
fn send(window: &PhoneWindow, t: &str, key: &str, index: i32, reply: &str) -> bool {
    let sent = backend::send(&Message {
        t,
        key,
        index: index.max(0) as u32,
        reply,
    });
    let worked = sent.is_ok();
    window.set_note_trouble(sent.err().unwrap_or_default().into());
    worked
}

/// A setup step: what it runs, and what to say when it works.
fn step(
    window: &PhoneWindow,
    work: impl FnOnce() -> (bool, String) + Send + 'static,
    done: &'static str,
) {
    window.set_busy(true);
    window.set_result("Working...".into());
    in_background(window, work, move |window, (ok, text)| {
        window.set_busy(false);
        window.set_result(if ok { done.into() } else { text.into() });
        check(window);
    });
}

fn connect(window: &PhoneWindow) {
    let weak = window.as_weak();
    macro_rules! on {
        ($callback:ident, |$w:ident $(, $arg:ident)*| $body:expr) => {
            let weak = weak.clone();
            window.$callback(move |$($arg),*| {
                if let Some($w) = weak.upgrade() {
                    $body;
                }
            });
        };
    }
    on!(on_toggle, |w| {
        w.set_busy(true);
        w.set_trouble("".into());
        in_background(
            &w,
            || backend::run_phone(&["toggle"], ""),
            |w, (ok, text)| {
                w.set_busy(false);
                if !ok {
                    w.set_trouble(text.into());
                }
            },
        )
    });
    on!(on_recheck, |w| check(&w));
    on!(on_open, |w, key| {
        if send(&w, "open", &key, 0, "") && !backend::panel_open() {
            in_background(&w, || backend::run_phone(&["up"], ""), |_, _| {});
        }
    });
    on!(on_act, |w, key, index, reply| {
        if send(&w, "action", &key, index, &reply) {
            w.set_replying("".into());
            w.set_draft("".into());
        }
    });
    on!(on_dismiss, |w, key| send(&w, "dismiss", &key, 0, ""));
    on!(on_set_app, |w, package, on| {
        if let Err(e) = backend::set_popup(&package, on) {
            eprintln!("could not save the choice for {package}: {e}");
            w.set_apps(model(Vec::new()));
        }
    });
    on!(on_pair, |w| step(
        &w,
        || {
            let (ok, text) = backend::run_phone(&["pair"], "");
            if ok {
                backend::restart_service()
            } else {
                (ok, text)
            }
        },
        "Paired.",
    ));
    on!(on_prepare, |w| step(
        &w,
        || backend::run_phone(&["prepare"], ""),
        "Ready.",
    ));
    on!(on_save_pin, |w, pin| {
        let line = format!("{pin}\n");
        step(
            &w,
            move || backend::run_phone(&["pin", "stdin"], &line),
            "PIN saved.",
        )
    });
    on!(on_forget_pin, |w| step(
        &w,
        || backend::run_phone(&["pin", "forget"], ""),
        "The PIN is no longer saved.",
    ));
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

fn main() -> Result<(), slint::PlatformError> {
    report_panics();
    let window = PhoneWindow::new()?;
    slint::set_xdg_app_id("com.breadway.breadpair")?;
    if let Ok(page) = std::env::var("BREADPAIR_APP_PAGE") {
        let pages = ["phone", "notifications", "apps", "setup", "about"];
        if let Some(n) = pages.iter().position(|p| *p == page) {
            window.set_page(n as i32);
        }
    }
    let _look = look::follow(&window);
    connect(&window);

    let shown = Rc::new(RefCell::new(Shown::default()));
    refresh(&window, &shown);
    check(&window);
    let timer = slint::Timer::default();
    let weak = window.as_weak();
    timer.start(
        slint::TimerMode::Repeated,
        Duration::from_secs(1),
        move || {
            if let Some(window) = weak.upgrade() {
                refresh(&window, &shown);
            }
        },
    );
    window.run()
}
