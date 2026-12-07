//! Minimal SYSTEM-level Windows daemon (`ugreen-daemon`) that hosts `sing-box.exe`
//! under a Windows Job Object and serves local UI commands over Named Pipe
//! `\\.\pipe\ugreen-connect-daemon` (avoiding daily UAC prompts).

use ugreen_connect_desktop_lib::daemon::{DaemonRequest, DaemonResponse, DAEMON_PIPE_PATH};
use ugreen_connect_desktop_lib::runner::{resolve_singbox_binary, SingBoxRunner};

#[cfg(windows)]
fn main() {
    use std::ffi::c_void;
    use std::fs::File;
    use std::io::{BufRead, BufReader, Write};
    use std::os::windows::io::FromRawHandle;

    const PIPE_ACCESS_DUPLEX: u32 = 0x0000_0003;
    const PIPE_TYPE_BYTE: u32 = 0x0000_0000;
    const PIPE_READMODE_BYTE: u32 = 0x0000_0000;
    const PIPE_WAIT: u32 = 0x0000_0000;
    const PIPE_UNLIMITED_INSTANCES: u32 = 255;
    const INVALID_HANDLE_VALUE: *mut c_void = -1isize as *mut c_void;

    #[link(name = "kernel32")]
    extern "system" {
        fn CreateNamedPipeW(
            lp_name: *const u16,
            dw_open_mode: u32,
            dw_pipe_mode: u32,
            n_max_instances: u32,
            n_out_buffer_size: u32,
            n_in_buffer_size: u32,
            n_default_time_out: u32,
            lp_security_attributes: *mut c_void,
        ) -> *mut c_void;
        fn ConnectNamedPipe(h_named_pipe: *mut c_void, lp_overlapped: *mut c_void) -> i32;
        fn DisconnectNamedPipe(h_named_pipe: *mut c_void) -> i32;
    }

    let runner = SingBoxRunner::default();
    let singbox_bin = resolve_singbox_binary();
    let pipe_name: Vec<u16> = DAEMON_PIPE_PATH
        .encode_utf16()
        .chain(std::iter::once(0))
        .collect();

    eprintln!(
        "ugreen-daemon listening on {} (sing-box={})",
        DAEMON_PIPE_PATH,
        singbox_bin.display()
    );

    loop {
        let handle = unsafe {
            CreateNamedPipeW(
                pipe_name.as_ptr(),
                PIPE_ACCESS_DUPLEX,
                PIPE_TYPE_BYTE | PIPE_READMODE_BYTE | PIPE_WAIT,
                PIPE_UNLIMITED_INSTANCES,
                65536,
                65536,
                0,
                std::ptr::null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE {
            eprintln!("CreateNamedPipeW failed, retrying...");
            std::thread::sleep(std::time::Duration::from_secs(1));
            continue;
        }

        unsafe {
            let _ = ConnectNamedPipe(handle, std::ptr::null_mut());
        }

        let mut file = unsafe { File::from_raw_handle(handle as _) };
        let mut reader = BufReader::new(file.try_clone().expect("clone pipe handle"));
        let mut line = String::new();
        if reader.read_line(&mut line).is_ok() && !line.trim().is_empty() {
            let resp = match serde_json::from_str::<DaemonRequest>(line.trim()) {
                Ok(DaemonRequest::Start {
                    config_json,
                    exit_id,
                    exit_name,
                    expected_exit_ip,
                }) => match runner.start(&singbox_bin, &config_json, exit_id, exit_name, expected_exit_ip) {
                    Ok(st) => DaemonResponse {
                        ok: true,
                        error: None,
                        status: Some(st),
                    },
                    Err(e) => DaemonResponse {
                        ok: false,
                        error: Some(e),
                        status: None,
                    },
                },
                Ok(DaemonRequest::Stop) => match runner.stop() {
                    Ok(st) => DaemonResponse {
                        ok: true,
                        error: None,
                        status: Some(st),
                    },
                    Err(e) => DaemonResponse {
                        ok: false,
                        error: Some(e),
                        status: None,
                    },
                },
                Ok(DaemonRequest::Status) => DaemonResponse {
                    ok: true,
                    error: None,
                    status: Some(runner.status()),
                },
                Err(e) => DaemonResponse {
                    ok: false,
                    error: Some(format!("invalid request: {e}")),
                    status: None,
                },
            };
            if let Ok(encoded) = serde_json::to_string(&resp) {
                let _ = writeln!(file, "{encoded}");
                let _ = file.flush();
            }
        }
        unsafe {
            let _ = DisconnectNamedPipe(handle);
        }
        drop(file);
    }
}

#[cfg(not(windows))]
fn main() {
    eprintln!("ugreen-daemon is only supported on Windows");
}
