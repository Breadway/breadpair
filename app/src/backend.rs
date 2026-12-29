//! Everything the window asks of the rest of breadpair: the daemon's socket,
//! the `phone` program, and the two settings files.

use std::{
    collections::BTreeMap,
    env, fs,
    io::{BufRead, BufReader, Write},
    os::unix::net::UnixStream,
    path::PathBuf,
    process::{Command, Stdio},
    time::Duration,
};

use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Status {
    pub connected: bool,
    pub level: u32,
    pub charging: bool,
    pub error: String,
    pub notifications: Vec<Notification>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
pub struct Notification {
    pub key: String,
    pub app: String,
    pub title: String,
    pub text: String,
    pub has_open: bool,
    pub actions: Vec<Action>,
}

#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
pub struct Action {
    pub i: u32,
    pub title: String,
    pub reply: bool,
}

/// What the app asks the daemon to pass on to the phone.
#[derive(Serialize)]
pub struct Message<'a> {
    pub t: &'a str,
    pub key: &'a str,
    pub index: u32,
    #[serde(skip_serializing_if = "str::is_empty")]
    pub reply: &'a str,
}

fn socket() -> PathBuf {
    let dir = env::var_os("XDG_RUNTIME_DIR").unwrap_or_else(|| "/tmp".into());
    PathBuf::from(dir).join("breadpair.sock")
}

fn ask(request: &serde_json::Value) -> Option<Status> {
    let mut stream = UnixStream::connect(socket()).ok()?;
    let limit = Some(Duration::from_millis(500));
    stream.set_read_timeout(limit).ok()?;
    stream.set_write_timeout(limit).ok()?;
    writeln!(stream, "{request}").ok()?;
    let mut line = String::new();
    BufReader::new(stream).read_line(&mut line).ok()?;
    serde_json::from_str(&line).ok()
}

/// The phone and its notifications, or None when the daemon is not running.
pub fn status() -> Option<Status> {
    ask(&serde_json::json!({ "list": true }))
}

pub fn send(message: &Message) -> Result<(), String> {
    match ask(&serde_json::json!({ "message": message })) {
        None => Err("The phone service is not running".into()),
        Some(s) if !s.error.is_empty() => Err(s.error),
        Some(_) => Ok(()),
    }
}

fn home() -> PathBuf {
    PathBuf::from(env::var_os("HOME").unwrap_or_default())
}

fn dir(var: &str, fallback: &str) -> PathBuf {
    env::var_os(var)
        .map(PathBuf::from)
        .unwrap_or_else(|| home().join(fallback))
        .join("breadpair")
}

fn state_dir() -> PathBuf {
    home().join(".local/state/breadpair")
}

/// Whether the phone's screen is open on this laptop.
pub fn panel_open() -> bool {
    let Ok(raw) = fs::read_to_string(state_dir().join("session.json")) else {
        return false;
    };
    let Ok(session) = serde_json::from_str::<serde_json::Value>(&raw) else {
        return false;
    };
    let pid = session["scrcpy_pid"].as_u64().unwrap_or(0);
    fs::read_to_string(format!("/proc/{pid}/comm")).is_ok_and(|c| c.trim() == "breadpair-panel")
}

/// The `phone` program installed beside this one, or the one on PATH.
fn phone() -> PathBuf {
    env::current_exe()
        .ok()
        .and_then(|exe| Some(exe.parent()?.join("phone")))
        .filter(|p| p.is_file())
        .unwrap_or_else(|| "phone".into())
}

/// Runs a program and returns whether it worked and what it printed. `input`
/// goes on stdin, for things that must not be in a process list.
fn run(program: PathBuf, args: &[&str], input: &str) -> (bool, String) {
    let child = Command::new(program)
        .args(args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn();
    let mut child = match child {
        Ok(c) => c,
        Err(e) => return (false, e.to_string()),
    };
    if let Some(mut stdin) = child.stdin.take() {
        let _ = stdin.write_all(input.as_bytes());
    }
    match child.wait_with_output() {
        Ok(out) => {
            let mut text = String::from_utf8_lossy(&out.stdout).into_owned();
            text.push_str(&String::from_utf8_lossy(&out.stderr));
            (out.status.success(), text.trim().to_string())
        }
        Err(e) => (false, e.to_string()),
    }
}

pub fn run_phone(args: &[&str], input: &str) -> (bool, String) {
    run(phone(), args, input)
}

pub fn restart_service() -> (bool, String) {
    run(
        "systemctl".into(),
        &["--user", "restart", "breadpair.service"],
        "",
    )
}

#[derive(Debug, PartialEq)]
pub enum Level {
    Ok,
    Note,
    Fail,
}

#[derive(Debug, PartialEq)]
pub struct Check {
    pub level: Level,
    pub name: String,
    pub fix: String,
}

/// Reads the lines of `phone doctor`.
pub fn parse_doctor(output: &str) -> Vec<Check> {
    let mut checks: Vec<Check> = Vec::new();
    for line in output.lines() {
        let found = [
            ("ok    ", Level::Ok),
            ("note  ", Level::Note),
            ("FAIL  ", Level::Fail),
        ]
        .into_iter()
        .find_map(|(prefix, level)| Some((level, line.strip_prefix(prefix)?)));
        if let Some((level, name)) = found {
            checks.push(Check {
                level,
                name: name.to_string(),
                fix: String::new(),
            });
        } else if let Some(last) = checks.last_mut().filter(|c| c.level == Level::Fail)
            && line.starts_with("      ")
        {
            last.fix = line.trim().to_string();
        }
    }
    checks
}

#[derive(Default, Deserialize, Serialize)]
struct Config {
    #[serde(default)]
    popups: Vec<String>,
}

fn config_path() -> PathBuf {
    dir("XDG_CONFIG_HOME", ".config").join("config.json")
}

fn read_config() -> Config {
    fs::read_to_string(config_path())
        .ok()
        .and_then(|raw| serde_json::from_str(&raw).ok())
        .unwrap_or_default()
}

/// Every app that can be picked, as (package, name, picked), sorted by name.
pub fn apps() -> Vec<(String, String, bool)> {
    let seen: BTreeMap<String, String> =
        fs::read_to_string(dir("XDG_STATE_HOME", ".local/state").join("apps.json"))
            .ok()
            .and_then(|raw| serde_json::from_str(&raw).ok())
            .unwrap_or_default();
    merge_apps(seen, &read_config().popups)
}

fn merge_apps(
    mut seen: BTreeMap<String, String>,
    picked: &[String],
) -> Vec<(String, String, bool)> {
    for package in picked {
        seen.entry(package.clone())
            .or_insert_with(|| package.clone());
    }
    let mut apps: Vec<_> = seen
        .into_iter()
        .map(|(package, name)| {
            let on = picked.contains(&package);
            (package, name, on)
        })
        .collect();
    apps.sort_by_key(|(_, name, _)| name.to_lowercase());
    apps
}

pub fn set_popup(package: &str, on: bool) -> std::io::Result<()> {
    let mut config = read_config();
    config.popups.retain(|p| p != package);
    if on {
        config.popups.push(package.to_string());
    }
    let path = config_path();
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)?;
    }
    let tmp = path.with_extension("tmp");
    fs::write(&tmp, serde_json::to_vec_pretty(&config)?)?;
    fs::rename(tmp, path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_doctor_output() {
        let checks = parse_doctor(
            "ok    found iw\nnote  no PIN saved\nFAIL  phone paired\n      plug in\nphone: x\n",
        );
        assert_eq!(checks.len(), 3);
        assert_eq!(checks[0].level, Level::Ok);
        assert_eq!(checks[2].fix, "plug in");
    }

    #[test]
    fn picked_apps_are_listed_even_before_they_send() {
        let seen = BTreeMap::from([("b".to_string(), "Beta".to_string())]);
        let apps = merge_apps(seen, &["a".to_string()]);
        assert_eq!(apps[0], ("a".into(), "a".into(), true));
        assert_eq!(apps[1], ("b".into(), "Beta".into(), false));
    }

    #[test]
    fn first_action_index_is_sent() {
        let m = Message {
            t: "action",
            key: "k",
            index: 0,
            reply: "",
        };
        assert_eq!(
            serde_json::to_string(&m).unwrap(),
            r#"{"t":"action","key":"k","index":0}"#
        );
    }
}
