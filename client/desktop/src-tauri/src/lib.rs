pub mod daemon;
pub mod diagnostics;
pub mod logger;
pub mod runner;
pub mod secret;
pub mod singbox;

use std::sync::Arc;

use tauri::{Manager, State};

use crate::daemon::{try_call_daemon, DaemonRequest};
use crate::diagnostics::{run_three_hop_diagnostics, DiagnosticsReport};
use crate::runner::{resolve_singbox_binary, SingBoxRunner, TunnelStatus};
use crate::singbox::{render_windows_singbox_config, ConnectContract, EnterprisePolicy};

struct AppRuntime {
    runner: Arc<SingBoxRunner>,
}

#[tauri::command]
fn app_version(app: tauri::AppHandle) -> String {
    app.package_info().version.to_string()
}

#[tauri::command]
fn connect_tunnel(
    state: State<'_, AppRuntime>,
    contract: ConnectContract,
    policy: EnterprisePolicy,
    control_url: String,
) -> Result<TunnelStatus, String> {
    let cp_host = extract_host(&control_url);
    let sb_log = logger::singbox_log_path();
    let sb_log_str = sb_log.to_string_lossy().into_owned();
    let rules_dir = logger::rules_dir();
    logger::log_line(
        "app",
        &format!(
            "connect_tunnel exit_id={} exit_name={} mode={} rules_dir={} singbox_log={}",
            contract.exit_id,
            contract.exit_name,
            contract.routing.mode,
            rules_dir.display(),
            sb_log_str
        ),
    );
    let config_json = render_windows_singbox_config(
        &contract,
        &policy,
        cp_host.as_deref(),
        Some(&sb_log_str),
        Some(&rules_dir),
    )?;

    let req = DaemonRequest::Start {
        config_json: config_json.clone(),
        exit_id: contract.exit_id,
        exit_name: contract.exit_name.clone(),
        expected_exit_ip: contract.expected_exit_ip.clone(),
    };
    if let Some(res) = try_call_daemon(&req) {
        return res;
    }

    // Phase 1 fallback: run sing-box directly under Windows Job Object when ugreen-daemon service is not installed.
    let bin = resolve_singbox_binary();
    state.runner.start(
        &bin,
        &config_json,
        contract.exit_id,
        contract.exit_name,
        contract.expected_exit_ip,
    )
}

#[tauri::command]
fn disconnect_tunnel(state: State<'_, AppRuntime>) -> Result<TunnelStatus, String> {
    if let Some(res) = try_call_daemon(&DaemonRequest::Stop) {
        return res;
    }
    state.runner.stop()
}

#[tauri::command]
fn tunnel_status(state: State<'_, AppRuntime>) -> TunnelStatus {
    if let Some(Ok(st)) = try_call_daemon(&DaemonRequest::Status) {
        return st;
    }
    state.runner.status()
}

#[tauri::command]
fn run_diagnostics(
    state: State<'_, AppRuntime>,
    control_url: String,
    nc_endpoint: Option<String>,
    expected_exit_ip: Option<String>,
) -> DiagnosticsReport {
    let st = tunnel_status(state);
    run_three_hop_diagnostics(
        &control_url,
        nc_endpoint.as_deref(),
        expected_exit_ip.as_deref().or(st.expected_exit_ip.as_deref()),
        st.connected,
    )
}

#[tauri::command]
fn save_refresh_token(token: String) -> Result<(), String> {
    secret::save_refresh_token(&token)
}

#[tauri::command]
fn load_refresh_token() -> Result<Option<String>, String> {
    secret::load_refresh_token()
}

#[tauri::command]
fn clear_refresh_token() -> Result<(), String> {
    secret::clear_refresh_token()
}

#[tauri::command]
fn write_client_log(line: String) {
    logger::log_line("ui", &line);
}

#[tauri::command]
fn log_dir_path() -> String {
    logger::logs_dir().to_string_lossy().into_owned()
}

fn extract_host(url: &str) -> Option<String> {
    let stripped = url
        .trim()
        .trim_start_matches("https://")
        .trim_start_matches("http://");
    let host_port = stripped.split('/').next()?;
    let host = host_port
        .rsplit_once(':')
        .map(|(h, _)| h)
        .unwrap_or(host_port)
        .trim_matches(|c| c == '[' || c == ']');
    if host.is_empty() {
        None
    } else {
        Some(host.to_string())
    }
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let runner = Arc::new(SingBoxRunner::default());
    let runner_for_exit = runner.clone();

    tauri::Builder::default()
        .manage(AppRuntime { runner })
        .invoke_handler(tauri::generate_handler![
            app_version,
            connect_tunnel,
            disconnect_tunnel,
            tunnel_status,
            run_diagnostics,
            save_refresh_token,
            load_refresh_token,
            clear_refresh_token,
            write_client_log,
            log_dir_path
        ])
        .setup(|app| {
            logger::log_line(
                "app",
                &format!(
                    "started version={} install_dir={} logs_dir={}",
                    app.package_info().version,
                    logger::install_dir().display(),
                    logger::logs_dir().display()
                ),
            );
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.center();
                let _ = window.show();
            }
            Ok(())
        })
        .on_window_event(move |_window, event| {
            if let tauri::WindowEvent::Destroyed = event {
                let _ = runner_for_exit.stop();
            }
        })
        .run(tauri::generate_context!())
        .expect("error while running UGREEN CONNECT desktop");
}
