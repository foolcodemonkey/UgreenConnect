use std::fs::{self, OpenOptions};
use std::io::Write;
use std::path::PathBuf;
use std::time::{SystemTime, UNIX_EPOCH};

/// Returns the installation directory (parent directory of the running executable).
pub fn install_dir() -> PathBuf {
    std::env::current_exe()
        .ok()
        .and_then(|p| p.parent().map(|d| d.to_path_buf()))
        .unwrap_or_else(|| PathBuf::from("."))
}

/// Returns `<install_dir>\logs` (creates it if needed; falls back to %LOCALAPPDATA%\UgreenConnect\logs
/// only if the install directory is not writable).
pub fn logs_dir() -> PathBuf {
    let primary = install_dir().join("logs");
    if ensure_writable_dir(&primary) {
        return primary;
    }
    let fallback = fallback_base_dir().join("logs");
    let _ = fs::create_dir_all(&fallback);
    fallback
}

/// Returns `<install_dir>\runtime` (creates it if needed; falls back to %LOCALAPPDATA%\UgreenConnect\runtime
/// only if the install directory is not writable).
pub fn runtime_dir() -> PathBuf {
    let primary = install_dir().join("runtime");
    if ensure_writable_dir(&primary) {
        return primary;
    }
    let fallback = fallback_base_dir().join("runtime");
    let _ = fs::create_dir_all(&fallback);
    fallback
}

pub fn singbox_log_path() -> PathBuf {
    logs_dir().join("sing-box.log")
}

pub fn singbox_stderr_log_path() -> PathBuf {
    logs_dir().join("sing-box-stderr.log")
}

pub fn client_log_path() -> PathBuf {
    logs_dir().join("client.log")
}

/// Returns `<install_dir>\rules` where bundled SagerNet `.srs` binary rule-sets live.
pub fn rules_dir() -> PathBuf {
    install_dir().join("rules")
}

pub fn log_line(category: &str, message: &str) {
    let ts = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let line = format!("[{ts}][{category}] {message}");
    eprintln!("{line}");

    let path = client_log_path();
    if let Ok(mut f) = OpenOptions::new().create(true).append(true).open(&path) {
        let _ = writeln!(f, "{line}");
    }
}

fn ensure_writable_dir(dir: &PathBuf) -> bool {
    if fs::create_dir_all(dir).is_err() {
        return false;
    }
    let probe = dir.join(".write_probe");
    match OpenOptions::new().create(true).write(true).open(&probe) {
        Ok(_) => {
            let _ = fs::remove_file(&probe);
            true
        }
        Err(_) => false,
    }
}

fn fallback_base_dir() -> PathBuf {
    if let Ok(local) = std::env::var("LOCALAPPDATA") {
        return PathBuf::from(local).join("UgreenConnect");
    }
    std::env::temp_dir().join("ugreen-connect")
}
