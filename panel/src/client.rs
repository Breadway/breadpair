//! Starts scrcpy-server on the phone over adb, accepts its three sockets, and
//! runs the video, audio and control reader threads.

use std::{
    fs::File,
    io::{Read, Write},
    net::{Ipv4Addr, SocketAddr, TcpListener, TcpStream},
    process::{Child, Command, Stdio},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, AtomicU64, Ordering},
        mpsc::{Receiver, Sender, channel},
    },
    thread::{self, JoinHandle},
    time::{Duration, Instant},
};

use crate::{
    audio::{AudioDecoder, AudioSink},
    video::{Picture, VideoDecoder},
};

// Used when `scrcpy --version` cannot be read.
const SERVER_VERSION: &str = "5.1";
const SERVER_REMOTE_PATH: &str = "/data/local/tmp/scrcpy-server.jar";
const CODEC_H264: u32 = 0x6832_3634;
const CODEC_OPUS: u32 = 0x6f70_7573;
const FLAG_CONFIG: u64 = 1 << 62;
const FLAG_KEY: u64 = 1 << 61;
const PTS_MASK: u64 = FLAG_KEY - 1;
const MAX_PACKET: u32 = 64 * 1024 * 1024;
const PORT_FIRST: u16 = 27183;
const PORT_LAST: u16 = 27199;

pub struct Options {
    pub serial: String,
    pub server_path: String,
    pub keep_active: bool,
    pub audio: bool,
    pub stay_awake: bool,
}

pub struct FrameData {
    pub picture: Picture,
    pub planes: Vec<u8>,
}

pub struct Shared {
    pub video: Mutex<Option<FrameData>>,
    pub frame_seq: AtomicU64,
    pub error: Mutex<Option<String>>,
    pub control: Mutex<Option<TcpStream>>,
    pub clipboard: Mutex<Vec<String>>,
    pub stop: AtomicBool,
    pub connected: AtomicBool,
    recycle: Mutex<Sender<Vec<u8>>>,
}

impl Shared {
    pub fn fail(&self, msg: impl Into<String>) {
        let msg = msg.into();
        {
            let mut e = self.error.lock().unwrap();
            if e.is_none() {
                eprintln!("ERROR: {msg}");
                *e = Some(msg);
            }
        }
        self.stop.store(true, Ordering::SeqCst);
    }

    pub fn send_control(&self, msg: &[u8]) {
        let mut guard = self.control.lock().unwrap();
        let Some(stream) = guard.as_mut() else {
            return;
        };
        if let Err(e) = stream.write_all(msg) {
            // Part of a message may be on the wire, so the stream is unusable.
            guard.take();
            drop(guard);
            self.fail(format!("lost the control connection: {e}"));
        }
    }

    pub fn return_buffer(&self, buffer: Vec<u8>) {
        let _ = self.recycle.lock().unwrap().send(buffer);
    }
}

pub fn make_shared() -> (Arc<Shared>, Receiver<Vec<u8>>) {
    let (tx, rx) = channel();
    (
        Arc::new(Shared {
            video: Mutex::new(None),
            frame_seq: AtomicU64::new(0),
            error: Mutex::new(None),
            control: Mutex::new(None),
            clipboard: Mutex::new(Vec::new()),
            stop: AtomicBool::new(false),
            connected: AtomicBool::new(false),
            recycle: Mutex::new(tx),
        }),
        rx,
    )
}

pub fn start(
    opts: Options,
    shared: Arc<Shared>,
    recycle: Receiver<Vec<u8>>,
    audio_sink: Option<Arc<AudioSink>>,
) -> JoinHandle<()> {
    thread::spawn(move || {
        if let Err(err) = run(opts, &shared, recycle, audio_sink)
            && !shared.stop.load(Ordering::SeqCst)
        {
            shared.fail(err);
        }
        shared.stop.store(true, Ordering::SeqCst);
        shared.control.lock().unwrap().take();
    })
}

fn run(
    opts: Options,
    shared: &Arc<Shared>,
    recycle: Receiver<Vec<u8>>,
    audio_sink: Option<Arc<AudioSink>>,
) -> Result<(), String> {
    let scid = random_scid()?;
    let socket_name = format!("scrcpy_{scid:08x}");
    let adb = adb_bin();
    adb_push(&adb, &opts.serial, &opts.server_path, shared)?;
    let port = open_forward(&adb, &opts.serial, &socket_name, shared)?;
    let mut guard = ServerGuard::new(adb.clone(), opts.serial.clone(), port);

    let mut cmd = Command::new(&adb);
    cmd.arg("-s")
        .arg(&opts.serial)
        .arg("shell")
        .arg(format!("CLASSPATH={SERVER_REMOTE_PATH}"))
        .arg("app_process")
        .arg("/")
        .arg("com.genymobile.scrcpy.Server")
        .arg(server_version())
        .arg(format!("scid={scid:08x}"))
        .arg("log_level=info")
        .arg(format!(
            "audio={}",
            if opts.audio { "true" } else { "false" }
        ))
        .arg("tunnel_forward=true");
    if opts.stay_awake {
        cmd.arg("stay_awake=true");
    }
    if opts.keep_active {
        cmd.arg("keep_active=true");
    }
    cmd.stdin(Stdio::null())
        .stdout(Stdio::inherit())
        .stderr(Stdio::inherit());
    guard.child = Some(
        cmd.spawn()
            .map_err(|e| format!("start the server command: {e}"))?,
    );

    let deadline = Instant::now() + Duration::from_secs(15);
    let child = guard
        .child
        .as_mut()
        .ok_or("the server command is not running")?;
    let (video, audio, control) = connect_sockets(port, opts.audio, shared, deadline, child)?;
    let _ = control.set_nodelay(true);
    let _ = control.set_write_timeout(Some(Duration::from_secs(2)));
    let writer = control
        .try_clone()
        .map_err(|e| format!("clone the control socket: {e}"))?;
    *shared.control.lock().unwrap() = Some(writer);
    shared.connected.store(true, Ordering::SeqCst);

    let mut handles: Vec<JoinHandle<Result<(), String>>> = Vec::new();
    {
        let shared = shared.clone();
        handles.push(thread::spawn(move || video_thread(video, shared, recycle)));
    }
    if let Some(audio_stream) = audio {
        let sink = audio_sink.ok_or_else(|| "audio socket without an audio sink".to_string())?;
        let shared = shared.clone();
        handles.push(thread::spawn(move || {
            audio_thread(audio_stream, shared, sink)
        }));
    }
    {
        let shared = shared.clone();
        handles.push(thread::spawn(move || control_reader(control, shared)));
    }

    while !shared.stop.load(Ordering::SeqCst) {
        if let Some(child) = guard.child.as_mut()
            && let Ok(Some(status)) = child.try_wait()
        {
            return Err(format!("the server exited unexpectedly ({status})"));
        }
        let mut i = 0;
        while i < handles.len() {
            if handles[i].is_finished() {
                let h = handles.remove(i);
                match h.join() {
                    Ok(Ok(())) => {}
                    Ok(Err(msg)) => {
                        if !shared.stop.load(Ordering::SeqCst) {
                            return Err(msg);
                        }
                    }
                    Err(_) => return Err("a mirror thread panicked".into()),
                }
            } else {
                i += 1;
            }
        }
        thread::sleep(Duration::from_millis(25));
    }
    for h in handles {
        let _ = h.join();
    }
    Ok(())
}

struct ServerGuard {
    adb: String,
    serial: String,
    port: u16,
    child: Option<Child>,
}

impl ServerGuard {
    fn new(adb: String, serial: String, port: u16) -> Self {
        Self {
            adb,
            serial,
            port,
            child: None,
        }
    }
}

impl Drop for ServerGuard {
    fn drop(&mut self) {
        if let Some(mut child) = self.child.take() {
            let _ = child.kill();
            let _ = child.wait();
        }
        let _ = Command::new(&self.adb)
            .arg("-s")
            .arg(&self.serial)
            .arg("forward")
            .arg("--remove")
            .arg(format!("tcp:{}", self.port))
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
    }
}

/// The server refuses a client whose version differs from its own, so take the
/// version from the installed package.
fn server_version() -> String {
    Command::new("scrcpy")
        .arg("--version")
        .output()
        .ok()
        .and_then(|out| parse_version(&String::from_utf8_lossy(&out.stdout)))
        .unwrap_or_else(|| SERVER_VERSION.into())
}

fn parse_version(output: &str) -> Option<String> {
    let mut words = output.lines().next()?.split_whitespace();
    if words.next()? != "scrcpy" {
        return None;
    }
    words.next().map(str::to_string)
}

fn adb_bin() -> String {
    std::env::var("ADB").unwrap_or_else(|_| "adb".into())
}

fn adb_output(adb: &str, serial: &str, args: &[&str]) -> Result<String, String> {
    let out = Command::new(adb)
        .arg("-s")
        .arg(serial)
        .args(args)
        .output()
        .map_err(|e| format!("run adb {}: {e}", args.join(" ")))?;
    if !out.status.success() {
        let err = String::from_utf8_lossy(&out.stderr);
        let msg = if err.trim().is_empty() {
            String::from_utf8_lossy(&out.stdout)
        } else {
            err
        };
        return Err(format!("adb {} failed: {}", args.join(" "), msg.trim()));
    }
    Ok(String::from_utf8_lossy(&out.stdout).into_owned())
}

fn adb_push(adb: &str, serial: &str, server_path: &str, shared: &Shared) -> Result<(), String> {
    if !std::path::Path::new(server_path).is_file() {
        return Err(format!("scrcpy-server was not found at {server_path}"));
    }
    if shared.stop.load(Ordering::SeqCst) {
        return Err("cancelled".into());
    }
    adb_output(adb, serial, &["push", server_path, SERVER_REMOTE_PATH]).map(|_| ())
}

fn open_forward(
    adb: &str,
    serial: &str,
    socket_name: &str,
    shared: &Shared,
) -> Result<u16, String> {
    let remote = format!("localabstract:{socket_name}");
    let mut last = String::from("no free port");
    for port in PORT_FIRST..=PORT_LAST {
        if shared.stop.load(Ordering::SeqCst) {
            return Err("cancelled".into());
        }
        if TcpListener::bind((Ipv4Addr::LOCALHOST, port)).is_err() {
            continue;
        }
        let local = format!("tcp:{port}");
        match adb_output(adb, serial, &["forward", &local, &remote]) {
            Ok(_) => return Ok(port),
            Err(e) => last = e,
        }
    }
    Err(format!("could not open an adb forward tunnel: {last}"))
}

fn random_scid() -> Result<u32, String> {
    let mut raw = [0u8; 4];
    File::open("/dev/urandom")
        .and_then(|mut f| f.read_exact(&mut raw))
        .map_err(|e| format!("read random bytes: {e}"))?;
    let n = u32::from_be_bytes(raw) & 0x7fff_ffff;
    Ok(if n == 0 { 1 } else { n })
}

fn connect_one(port: u16, stop: &AtomicBool, deadline: Instant) -> Result<TcpStream, String> {
    let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
    loop {
        if stop.load(Ordering::SeqCst) {
            return Err("cancelled".into());
        }
        match TcpStream::connect_timeout(&addr, Duration::from_millis(500)) {
            Ok(s) => return Ok(s),
            Err(e) => {
                if Instant::now() >= deadline {
                    return Err(format!("could not connect to the server tunnel: {e}"));
                }
            }
        }
        thread::sleep(Duration::from_millis(40));
    }
}

fn connect_sockets(
    port: u16,
    audio: bool,
    shared: &Shared,
    deadline: Instant,
    server: &mut Child,
) -> Result<(TcpStream, Option<TcpStream>, TcpStream), String> {
    // Video is the first socket. The server writes one dummy byte when it
    // accepts this socket, then waits for the audio and control connections
    // before sending its 64-byte device metadata.
    let mut video = loop {
        let mut s = connect_one(port, &shared.stop, deadline)?;
        let _ = s.set_read_timeout(Some(Duration::from_millis(400)));
        let mut dummy = [0u8; 1];
        match read_exact_deadline(
            &mut s,
            &mut dummy,
            &shared.stop,
            Instant::now() + Duration::from_millis(600),
        ) {
            Ok(()) => break s,
            Err(ReadError::Stopped) => return Err("cancelled".into()),
            Err(_) => {
                if let Ok(Some(status)) = server.try_wait() {
                    return Err(format!("the server exited before connecting ({status})"));
                }
                if Instant::now() >= deadline {
                    return Err("the server did not accept the video connection".into());
                }
                // adb accepts and then closes until the server is listening.
                thread::sleep(Duration::from_millis(40));
            }
        }
    };
    let mut audio_stream = None;
    if audio {
        let s = connect_one(port, &shared.stop, deadline)?;
        audio_stream = Some(s);
    }
    let control = connect_one(port, &shared.stop, deadline)?;
    // Now the server sends its device metadata on the video socket.
    let _ = video.set_read_timeout(Some(Duration::from_millis(200)));
    let mut meta = [0u8; 64];
    match read_exact_deadline(&mut video, &mut meta, &shared.stop, deadline) {
        Ok(()) => {}
        Err(ReadError::Stopped) => return Err("cancelled".into()),
        Err(e) => return Err(format!("read device metadata: {e}")),
    }
    let end = meta.iter().position(|&b| b == 0).unwrap_or(meta.len());
    eprintln!("info: device {}", String::from_utf8_lossy(&meta[..end]));
    if let Some(s) = audio_stream.as_ref() {
        let _ = s.set_read_timeout(Some(Duration::from_millis(200)));
    }
    let _ = control.set_read_timeout(Some(Duration::from_millis(200)));
    Ok((video, audio_stream, control))
}

#[derive(Debug)]
enum ReadError {
    Stopped,
    Eof,
    TimedOut,
    Io(String),
}

impl std::fmt::Display for ReadError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Stopped => write!(f, "stopped"),
            Self::Eof => write!(f, "device disconnected"),
            Self::TimedOut => write!(f, "timed out"),
            Self::Io(e) => write!(f, "{e}"),
        }
    }
}

fn read_exact_loop(
    stream: &mut TcpStream,
    buf: &mut [u8],
    stop: &AtomicBool,
) -> Result<(), ReadError> {
    let mut off = 0;
    while off < buf.len() {
        if stop.load(Ordering::SeqCst) {
            return Err(ReadError::Stopped);
        }
        match stream.read(&mut buf[off..]) {
            Ok(0) => return Err(ReadError::Eof),
            Ok(n) => off += n,
            Err(e)
                if matches!(
                    e.kind(),
                    std::io::ErrorKind::WouldBlock
                        | std::io::ErrorKind::TimedOut
                        | std::io::ErrorKind::Interrupted
                ) => {}
            Err(e) => return Err(ReadError::Io(e.to_string())),
        }
    }
    Ok(())
}

fn read_exact_deadline(
    stream: &mut TcpStream,
    buf: &mut [u8],
    stop: &AtomicBool,
    deadline: Instant,
) -> Result<(), ReadError> {
    let mut off = 0;
    while off < buf.len() {
        if stop.load(Ordering::SeqCst) {
            return Err(ReadError::Stopped);
        }
        if Instant::now() >= deadline {
            return Err(ReadError::TimedOut);
        }
        match stream.read(&mut buf[off..]) {
            Ok(0) => return Err(ReadError::Eof),
            Ok(n) => off += n,
            Err(e)
                if matches!(
                    e.kind(),
                    std::io::ErrorKind::WouldBlock
                        | std::io::ErrorKind::TimedOut
                        | std::io::ErrorKind::Interrupted
                ) => {}
            Err(e) => return Err(ReadError::Io(e.to_string())),
        }
    }
    Ok(())
}

fn video_thread(
    mut stream: TcpStream,
    shared: Arc<Shared>,
    recycle: Receiver<Vec<u8>>,
) -> Result<(), String> {
    let mut codec = [0u8; 4];
    match read_exact_loop(&mut stream, &mut codec, &shared.stop) {
        Ok(()) => {}
        Err(ReadError::Stopped) => return Ok(()),
        Err(e) => return Err(format!("video header: {e}")),
    }
    let codec = u32::from_be_bytes(codec);
    if codec == 0 {
        return Err("video stream disabled by the device".into());
    }
    if codec == 1 {
        return Err("video stream configuration error on the device".into());
    }
    if codec != CODEC_H264 {
        return Err(format!("unsupported video codec 0x{codec:08x}"));
    }
    let mut decoder = VideoDecoder::new()?;
    let mut header = [0u8; 12];
    let mut payload = Vec::new();
    let mut out = Vec::new();
    loop {
        match read_exact_loop(&mut stream, &mut header, &shared.stop) {
            Ok(()) => {}
            Err(ReadError::Stopped) => return Ok(()),
            Err(e) => return Err(format!("video: {e}")),
        }
        if header[0] & 0x80 != 0 {
            // A new session header (initial size or rotation): start a fresh decoder.
            decoder = VideoDecoder::new()?;
            continue;
        }
        let pts_flags = u64::from_be_bytes(header[0..8].try_into().unwrap());
        let len = u32::from_be_bytes(header[8..12].try_into().unwrap());
        if len == 0 || len > MAX_PACKET {
            return Err(format!("invalid video packet size {len}"));
        }
        payload.resize(len as usize, 0);
        match read_exact_loop(&mut stream, &mut payload, &shared.stop) {
            Ok(()) => {}
            Err(ReadError::Stopped) => return Ok(()),
            Err(e) => return Err(format!("video packet: {e}")),
        }
        let config = pts_flags & FLAG_CONFIG != 0;
        let key = pts_flags & FLAG_KEY != 0;
        let pts = (pts_flags & PTS_MASK) as i64;
        if let Ok(mut old) = recycle.try_recv() {
            old.clear();
            out = old;
        }
        match decoder.decode(&payload, pts, key, config, &mut out) {
            Ok(Some(picture)) => {
                let planes = std::mem::take(&mut out);
                let mut guard = shared.video.lock().unwrap();
                *guard = Some(FrameData { picture, planes });
                shared.frame_seq.fetch_add(1, Ordering::Release);
            }
            Ok(None) => {}
            Err(e) => return Err(format!("video decode: {e}")),
        }
    }
}

fn audio_thread(
    mut stream: TcpStream,
    shared: Arc<Shared>,
    sink: Arc<AudioSink>,
) -> Result<(), String> {
    let mut codec = [0u8; 4];
    match read_exact_loop(&mut stream, &mut codec, &shared.stop) {
        Ok(()) => {}
        Err(ReadError::Stopped) => return Ok(()),
        Err(e) => return Err(format!("audio: {e}")),
    }
    let codec = u32::from_be_bytes(codec);
    if codec == 0 {
        // The device cannot capture audio. The mirror carries on without it.
        eprintln!("warning: the phone is not sending audio");
        return Ok(());
    }
    if codec == 1 {
        return Err("audio stream configuration error on the device".into());
    }
    if codec != CODEC_OPUS {
        return Err(format!("unsupported audio codec 0x{codec:08x}"));
    }
    let mut decoder = match AudioDecoder::new() {
        Ok(d) => Some(d),
        Err(e) => {
            eprintln!("warning: audio decoder unavailable: {e}");
            None
        }
    };
    let mut header = [0u8; 12];
    let mut payload = Vec::new();
    loop {
        match read_exact_loop(&mut stream, &mut header, &shared.stop) {
            Ok(()) => {}
            Err(ReadError::Stopped) => return Ok(()),
            Err(e) => return Err(format!("audio: {e}")),
        }
        if header[0] & 0x80 != 0 {
            return Err("unexpected session header on the audio stream".into());
        }
        let pts_flags = u64::from_be_bytes(header[0..8].try_into().unwrap());
        let len = u32::from_be_bytes(header[8..12].try_into().unwrap());
        if len == 0 || len > MAX_PACKET {
            return Err(format!("invalid audio packet size {len}"));
        }
        payload.resize(len as usize, 0);
        match read_exact_loop(&mut stream, &mut payload, &shared.stop) {
            Ok(()) => {}
            Err(ReadError::Stopped) => return Ok(()),
            Err(e) => return Err(format!("audio packet: {e}")),
        }
        if pts_flags & FLAG_CONFIG != 0 {
            continue;
        }
        if let Some(dec) = decoder.as_mut()
            && let Err(e) = dec.decode(&payload, &sink)
        {
            eprintln!("warning: audio decode: {e}");
            decoder = None;
        }
    }
}

fn control_reader(mut stream: TcpStream, shared: Arc<Shared>) -> Result<(), String> {
    let mut kind = [0u8; 1];
    loop {
        match read_exact_loop(&mut stream, &mut kind, &shared.stop) {
            Ok(()) => {}
            Err(ReadError::Stopped) => return Ok(()),
            Err(e) => return Err(format!("control: {e}")),
        }
        match kind[0] {
            0 => {
                let mut len = [0u8; 4];
                match read_exact_loop(&mut stream, &mut len, &shared.stop) {
                    Ok(()) => {}
                    Err(ReadError::Stopped) => return Ok(()),
                    Err(e) => return Err(format!("clipboard message: {e}")),
                }
                let len = u32::from_be_bytes(len);
                if len > 1 << 18 {
                    return Err(format!("invalid clipboard message size {len}"));
                }
                let mut data = vec![0u8; len as usize];
                if !data.is_empty() {
                    match read_exact_loop(&mut stream, &mut data, &shared.stop) {
                        Ok(()) => {}
                        Err(ReadError::Stopped) => return Ok(()),
                        Err(e) => return Err(format!("clipboard text: {e}")),
                    }
                }
                shared
                    .clipboard
                    .lock()
                    .unwrap()
                    .push(String::from_utf8_lossy(&data).into_owned());
            }
            1 => {
                let mut seq = [0u8; 8];
                match read_exact_loop(&mut stream, &mut seq, &shared.stop) {
                    Ok(()) => {}
                    Err(ReadError::Stopped) => return Ok(()),
                    Err(e) => return Err(format!("clipboard ack: {e}")),
                }
            }
            2 => {
                let mut head = [0u8; 4];
                match read_exact_loop(&mut stream, &mut head, &shared.stop) {
                    Ok(()) => {}
                    Err(ReadError::Stopped) => return Ok(()),
                    Err(e) => return Err(format!("uhid output: {e}")),
                }
                let size = u16::from_be_bytes([head[2], head[3]]) as usize;
                let mut data = vec![0u8; size];
                if size > 0 {
                    match read_exact_loop(&mut stream, &mut data, &shared.stop) {
                        Ok(()) => {}
                        Err(ReadError::Stopped) => return Ok(()),
                        Err(e) => return Err(format!("uhid output: {e}")),
                    }
                }
            }
            other => return Err(format!("unknown device message type {other}")),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_the_scrcpy_version() {
        assert_eq!(
            parse_version("scrcpy 5.1 <https://example>\n\nDependencies").as_deref(),
            Some("5.1")
        );
        assert_eq!(parse_version("error"), None);
    }
}
