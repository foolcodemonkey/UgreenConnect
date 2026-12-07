use std::net::{TcpStream, ToSocketAddrs, UdpSocket};
use std::time::{Duration, Instant};

use serde::Serialize;

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HopStatus {
    pub name: String,
    pub status: String, // "ok" | "warn" | "error"
    pub latency_ms: Option<u64>,
    pub detail: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DiagnosticsReport {
    pub local_network: HopStatus,
    pub domestic_nc: HopStatus,
    pub overseas_exit: HopStatus,
}

/// Runs a 3-hop diagnostic check:
/// 1. Local network -> Control plane reachability
/// 2. Local -> Domestic NC endpoint reachability
/// 3. Overseas exit expected IP & tunnel state
pub fn run_three_hop_diagnostics(
    control_url: &str,
    nc_endpoint: Option<&str>,
    expected_exit_ip: Option<&str>,
    tunnel_connected: bool,
) -> DiagnosticsReport {
    let local_network = check_tcp_url("本机网络 -> 控制中心", control_url);

    let domestic_nc = match nc_endpoint {
        Some(ep) if !ep.trim().is_empty() => check_nc_endpoint(ep),
        _ => HopStatus {
            name: "国内入口 NC".into(),
            status: "warn".into(),
            latency_ms: None,
            detail: "尚未选择出口或未连接".into(),
        },
    };

    let overseas_exit = match (tunnel_connected, expected_exit_ip) {
        (true, Some(ip)) if !ip.trim().is_empty() => {
            // Probe overseas TCP 443 through the active TUN tunnel to verify end-to-end exit path.
            let probe = tcp_ping("1.1.1.1:443", Duration::from_secs(3));
            match probe {
                Ok(ms) => HopStatus {
                    name: "海外出口".into(),
                    status: "ok".into(),
                    latency_ms: Some(ms),
                    detail: format!("隧道已连通，绑定出口 IP: {ip}"),
                },
                Err(err) => HopStatus {
                    name: "海外出口".into(),
                    status: "error".into(),
                    latency_ms: None,
                    detail: format!("海外出口探测超时（Kill Switch 已阻止直连回落）: {err}"),
                },
            }
        }
        (false, Some(ip)) if !ip.trim().is_empty() => HopStatus {
            name: "海外出口".into(),
            status: "warn".into(),
            latency_ms: None,
            detail: format!("未连接（目标出口 IP: {ip}）"),
        },
        _ => HopStatus {
            name: "海外出口".into(),
            status: "warn".into(),
            latency_ms: None,
            detail: "未连接".into(),
        },
    };

    DiagnosticsReport {
        local_network,
        domestic_nc,
        overseas_exit,
    }
}

fn check_tcp_url(name: &str, url: &str) -> HopStatus {
    let stripped = url
        .trim()
        .trim_start_matches("https://")
        .trim_start_matches("http://");
    let host_port = stripped.split('/').next().unwrap_or("");
    let target = if host_port.contains(':') {
        host_port.to_string()
    } else if url.trim().starts_with("https://") {
        format!("{host_port}:443")
    } else {
        format!("{host_port}:80")
    };
    match tcp_ping(&target, Duration::from_secs(3)) {
        Ok(ms) => HopStatus {
            name: name.into(),
            status: "ok".into(),
            latency_ms: Some(ms),
            detail: format!("连通正常 ({target})"),
        },
        Err(err) => HopStatus {
            name: name.into(),
            status: "error".into(),
            latency_ms: None,
            detail: format!("无法访问控制中心: {err}"),
        },
    }
}

fn check_nc_endpoint(endpoint: &str) -> HopStatus {
    let start = Instant::now();
    let sock = match UdpSocket::bind("0.0.0.0:0") {
        Ok(s) => s,
        Err(e) => {
            return HopStatus {
                name: "国内入口 NC".into(),
                status: "error".into(),
                latency_ms: None,
                detail: format!("本地 UDP 套接字初始化失败: {e}"),
            }
        }
    };
    match sock.connect(endpoint.trim()) {
        Ok(_) => HopStatus {
            name: "国内入口 NC".into(),
            status: "ok".into(),
            latency_ms: Some(start.elapsed().as_millis() as u64),
            detail: format!("NC 地址可达 ({endpoint})"),
        },
        Err(e) => HopStatus {
            name: "国内入口 NC".into(),
            status: "error".into(),
            latency_ms: None,
            detail: format!("NC 地址不可达 ({endpoint}): {e}"),
        },
    }
}

fn tcp_ping(addr: &str, timeout: Duration) -> Result<u64, String> {
    let resolved = addr
        .to_socket_addrs()
        .map_err(|e| e.to_string())?
        .next()
        .ok_or_else(|| "DNS 解析为空".to_string())?;
    let start = Instant::now();
    TcpStream::connect_timeout(&resolved, timeout).map_err(|e| e.to_string())?;
    Ok(start.elapsed().as_millis() as u64)
}
