use std::io::{BufRead, BufReader, Write};

use serde::{Deserialize, Serialize};

use crate::runner::TunnelStatus;

pub const DAEMON_PIPE_PATH: &str = r"\\.\pipe\ugreen-connect-daemon";

#[derive(Debug, Serialize, Deserialize)]
#[serde(tag = "cmd", rename_all = "snake_case")]
pub enum DaemonRequest {
    Start {
        config_json: serde_json::Value,
        exit_id: i64,
        exit_name: String,
        expected_exit_ip: String,
    },
    Stop,
    Status,
}

#[derive(Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DaemonResponse {
    pub ok: bool,
    pub error: Option<String>,
    pub status: Option<TunnelStatus>,
}

/// Attempts to talk to the installed Windows Service (`ugreen-daemon`) over Named Pipe.
/// Returns `None` if the service pipe is not running (allowing Phase 1 local fallback).
#[cfg(windows)]
pub fn try_call_daemon(req: &DaemonRequest) -> Option<Result<TunnelStatus, String>> {
    use std::fs::OpenOptions;

    let mut pipe = match OpenOptions::new().read(true).write(true).open(DAEMON_PIPE_PATH) {
        Ok(f) => f,
        Err(_) => return None,
    };

    let payload = match serde_json::to_string(req) {
        Ok(s) => s,
        Err(e) => return Some(Err(format!("encode daemon request: {e}"))),
    };
    if let Err(e) = writeln!(pipe, "{payload}") {
        return Some(Err(format!("write daemon pipe: {e}")));
    }
    let _ = pipe.flush();

    let mut reader = BufReader::new(pipe);
    let mut line = String::new();
    if let Err(e) = reader.read_line(&mut line) {
        return Some(Err(format!("read daemon pipe: {e}")));
    }
    let resp: DaemonResponse = match serde_json::from_str(line.trim()) {
        Ok(r) => r,
        Err(e) => return Some(Err(format!("decode daemon response: {e}"))),
    };
    if resp.ok {
        match resp.status {
            Some(st) => Some(Ok(st)),
            None => Some(Err("daemon returned empty status".into())),
        }
    } else {
        Some(Err(resp.error.unwrap_or_else(|| "daemon error".into())))
    }
}

#[cfg(not(windows))]
pub fn try_call_daemon(_req: &DaemonRequest) -> Option<Result<TunnelStatus, String>> {
    None
}
