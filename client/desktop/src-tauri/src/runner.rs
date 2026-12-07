use std::fs::{self, OpenOptions};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::Mutex;

use serde::{Deserialize, Serialize};

use crate::logger;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct TunnelStatus {
    pub connected: bool,
    pub exit_id: Option<i64>,
    pub exit_name: Option<String>,
    pub expected_exit_ip: Option<String>,
    pub pid: Option<u32>,
    pub config_path: Option<String>,
}

pub struct SingBoxRunner {
    inner: Mutex<RunnerState>,
}

struct RunnerState {
    child: Option<Child>,
    #[cfg(windows)]
    job_handle: usize,
    exit_id: Option<i64>,
    exit_name: Option<String>,
    expected_exit_ip: Option<String>,
    config_path: Option<PathBuf>,
}

impl Default for SingBoxRunner {
    fn default() -> Self {
        Self {
            inner: Mutex::new(RunnerState {
                child: None,
                #[cfg(windows)]
                job_handle: 0,
                exit_id: None,
                exit_name: None,
                expected_exit_ip: None,
                config_path: None,
            }),
        }
    }
}

impl SingBoxRunner {
    pub fn start(
        &self,
        singbox_bin: &Path,
        config_json: &serde_json::Value,
        exit_id: i64,
        exit_name: String,
        expected_exit_ip: String,
    ) -> Result<TunnelStatus, String> {
        // Stop any existing sing-box process cleanly before starting the new tunnel.
        self.stop()?;

        if !singbox_bin.exists() {
            return Err(format!(
                "找不到 sing-box 可执行文件: {}（请将 sing-box.exe 放在程序同目录或设置 UGREEN_SINGBOX_BIN）",
                singbox_bin.display()
            ));
        }

        let runtime_dir = logger::runtime_dir();
        fs::create_dir_all(&runtime_dir)
            .map_err(|e| format!("create runtime dir failed: {e}"))?;
        let config_path = runtime_dir.join("sing-box.json");
        let pretty = serde_json::to_string_pretty(config_json)
            .map_err(|e| format!("serialize sing-box json: {e}"))?;
        fs::write(&config_path, pretty).map_err(|e| format!("write sing-box.json: {e}"))?;

        let stderr_path = logger::singbox_stderr_log_path();
        let stdout_stdio = OpenOptions::new()
            .create(true)
            .append(true)
            .open(&stderr_path)
            .map(Stdio::from)
            .unwrap_or_else(|_| Stdio::null());
        let stderr_stdio = OpenOptions::new()
            .create(true)
            .append(true)
            .open(&stderr_path)
            .map(Stdio::from)
            .unwrap_or_else(|_| Stdio::null());

        logger::log_line(
            "runner",
            &format!(
                "starting sing-box bin={} config={} exit_id={} exit_name={} expected_ip={}",
                singbox_bin.display(),
                config_path.display(),
                exit_id,
                exit_name,
                expected_exit_ip
            ),
        );

        let mut cmd = Command::new(singbox_bin);
        cmd.arg("run")
            .arg("-c")
            .arg(&config_path)
            .stdin(Stdio::null())
            .stdout(stdout_stdio)
            .stderr(stderr_stdio);

        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            const CREATE_NO_WINDOW: u32 = 0x0800_0000;
            cmd.creation_flags(CREATE_NO_WINDOW);
        }

        let mut child = cmd
            .spawn()
            .map_err(|e| {
                logger::log_line("runner", &format!("failed to launch sing-box: {e}"));
                format!("failed to launch sing-box: {e}")
            })?;
        let pid = child.id();

        // Wait briefly to detect immediate config/permission crash so UI never shows false Connected.
        std::thread::sleep(std::time::Duration::from_millis(400));
        if let Ok(Some(exit_status)) = child.try_wait() {
            let err_tail = fs::read_to_string(&stderr_path)
                .ok()
                .and_then(|s| s.lines().rev().find(|l| !l.trim().is_empty()).map(str::to_string))
                .unwrap_or_else(|| format!("exit status {exit_status}"));
            logger::log_line("runner", &format!("sing-box exited immediately pid={pid}: {err_tail}"));
            return Err(format!("sing-box 启动失败: {err_tail}"));
        }
        logger::log_line("runner", &format!("sing-box started pid={pid}"));

        #[cfg(windows)]
        let job_handle = attach_windows_job_object(&child)?;

        let mut st = self.inner.lock().map_err(|_| "runner lock poisoned")?;
        st.child = Some(child);
        #[cfg(windows)]
        {
            st.job_handle = job_handle;
        }
        st.exit_id = Some(exit_id);
        st.exit_name = Some(exit_name.clone());
        st.expected_exit_ip = Some(expected_exit_ip.clone());
        st.config_path = Some(config_path.clone());

        Ok(TunnelStatus {
            connected: true,
            exit_id: Some(exit_id),
            exit_name: Some(exit_name),
            expected_exit_ip: Some(expected_exit_ip),
            pid: Some(pid),
            config_path: Some(config_path.to_string_lossy().into_owned()),
        })
    }

    pub fn stop(&self) -> Result<TunnelStatus, String> {
        let mut st = self.inner.lock().map_err(|_| "runner lock poisoned")?;
        if let Some(mut child) = st.child.take() {
            let pid = child.id();
            let _ = child.kill();
            let _ = child.wait();
            logger::log_line("runner", &format!("sing-box stopped pid={pid}"));
        }
        #[cfg(windows)]
        if st.job_handle != 0 {
            close_windows_handle(st.job_handle);
            st.job_handle = 0;
        }
        st.exit_id = None;
        st.exit_name = None;
        st.expected_exit_ip = None;
        Ok(TunnelStatus {
            connected: false,
            exit_id: None,
            exit_name: None,
            expected_exit_ip: None,
            pid: None,
            config_path: st
                .config_path
                .as_ref()
                .map(|p| p.to_string_lossy().into_owned()),
        })
    }

    pub fn status(&self) -> TunnelStatus {
        let mut st = match self.inner.lock() {
            Ok(s) => s,
            Err(_) => {
                return TunnelStatus {
                    connected: false,
                    exit_id: None,
                    exit_name: None,
                    expected_exit_ip: None,
                    pid: None,
                    config_path: None,
                }
            }
        };
        let mut alive = false;
        let mut pid = None;
        if let Some(child) = st.child.as_mut() {
            match child.try_wait() {
                Ok(None) => {
                    alive = true;
                    pid = Some(child.id());
                }
                _ => {
                    st.child = None;
                    st.exit_id = None;
                    st.exit_name = None;
                    st.expected_exit_ip = None;
                }
            }
        }
        TunnelStatus {
            connected: alive,
            exit_id: if alive { st.exit_id } else { None },
            exit_name: if alive { st.exit_name.clone() } else { None },
            expected_exit_ip: if alive {
                st.expected_exit_ip.clone()
            } else {
                None
            },
            pid,
            config_path: st
                .config_path
                .as_ref()
                .map(|p| p.to_string_lossy().into_owned()),
        }
    }
}

impl Drop for SingBoxRunner {
    fn drop(&mut self) {
        let _ = self.stop();
    }
}

pub fn resolve_singbox_binary() -> PathBuf {
    if let Ok(env_path) = std::env::var("UGREEN_SINGBOX_BIN") {
        let p = PathBuf::from(env_path);
        if p.exists() {
            return p;
        }
    }
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let candidate = dir.join("sing-box.exe");
            if candidate.exists() {
                return candidate;
            }
        }
    }
    PathBuf::from("sing-box.exe")
}

/// Bind sing-box.exe to a Windows Job Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
/// If this process or ugreen-daemon crashes or is killed in Task Manager, Windows kernel
/// immediately kills sing-box.exe and destroys wintun + all its routes (anti-disconnect).
#[cfg(windows)]
fn attach_windows_job_object(child: &Child) -> Result<usize, String> {
    use std::ffi::c_void;
    use std::os::windows::io::AsRawHandle;

    #[repr(C)]
    struct IoCounters {
        read_operation_count: u64,
        write_operation_count: u64,
        other_operation_count: u64,
        read_transfer_count: u64,
        write_transfer_count: u64,
        other_transfer_count: u64,
    }

    #[repr(C)]
    struct JobObjectBasicLimitInformation {
        per_process_user_time_limit: i64,
        per_job_user_time_limit: i64,
        limit_flags: u32,
        minimum_working_set_size: usize,
        maximum_working_set_size: usize,
        active_process_limit: u32,
        affinity: usize,
        priority_class: u32,
        scheduling_class: u32,
    }

    #[repr(C)]
    struct JobObjectExtendedLimitInformation {
        basic_limit_information: JobObjectBasicLimitInformation,
        io_info: IoCounters,
        process_memory_limit: usize,
        job_memory_limit: usize,
        peak_process_memory_used: usize,
        peak_job_memory_used: usize,
    }

    const JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS: u32 = 9;
    const JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: u32 = 0x0000_2000;

    #[link(name = "kernel32")]
    extern "system" {
        fn CreateJobObjectW(lp_job_attributes: *mut c_void, lp_name: *const u16) -> *mut c_void;
        fn SetInformationJobObject(
            h_job: *mut c_void,
            job_object_info_class: u32,
            lp_job_object_info: *const c_void,
            cb_job_object_info_length: u32,
        ) -> i32;
        fn AssignProcessToJobObject(h_job: *mut c_void, h_process: *mut c_void) -> i32;
        fn CloseHandle(h_object: *mut c_void) -> i32;
    }

    unsafe {
        let job = CreateJobObjectW(std::ptr::null_mut(), std::ptr::null());
        if job.is_null() {
            return Err("CreateJobObjectW failed".into());
        }
        let mut info: JobObjectExtendedLimitInformation = std::mem::zeroed();
        info.basic_limit_information.limit_flags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        let ok = SetInformationJobObject(
            job,
            JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS,
            &info as *const _ as *const c_void,
            std::mem::size_of::<JobObjectExtendedLimitInformation>() as u32,
        );
        if ok == 0 {
            CloseHandle(job);
            return Err("SetInformationJobObject failed".into());
        }
        let proc_handle = child.as_raw_handle() as *mut c_void;
        if AssignProcessToJobObject(job, proc_handle) == 0 {
            CloseHandle(job);
            return Err("AssignProcessToJobObject failed".into());
        }
        Ok(job as usize)
    }
}

#[cfg(windows)]
fn close_windows_handle(handle: usize) {
    use std::ffi::c_void;
    #[link(name = "kernel32")]
    extern "system" {
        fn CloseHandle(h_object: *mut c_void) -> i32;
    }
    unsafe {
        let _ = CloseHandle(handle as *mut c_void);
    }
}
