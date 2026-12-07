use std::path::Path;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ConnectContract {
    pub exit_id: i64,
    pub exit_name: String,
    #[serde(default)]
    pub exit_type: String,
    pub expected_exit_ip: String,
    pub primary: WireGuardConfig,
    pub routing: RoutingConfig,
    #[serde(default)]
    pub policy_version: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct WireGuardConfig {
    #[serde(rename = "type")]
    pub kind: String,
    pub endpoint: String,
    pub server_public_key: String,
    pub client_private_key: String,
    #[serde(default)]
    pub client_public_key: String,
    pub client_address: String,
    #[serde(default = "default_mtu")]
    pub mtu: u16,
}

fn default_mtu() -> u16 {
    1280
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RoutingConfig {
    #[serde(default = "default_mode")]
    pub mode: String,
    #[serde(default = "default_business_packs")]
    pub business_packs: Vec<String>,
    #[serde(default)]
    pub bypass_cidrs: Vec<String>,
    #[serde(default = "default_kill_switch")]
    pub kill_switch: bool,
    #[serde(default = "default_block_webrtc_stun")]
    pub block_webrtc_stun: bool,
}

fn default_mode() -> String {
    "whitelist_only".to_string()
}

fn default_business_packs() -> Vec<String> {
    vec!["ecommerce".to_string(), "ai".to_string()]
}

fn default_kill_switch() -> bool {
    true
}

fn default_block_webrtc_stun() -> bool {
    true
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct EnterprisePolicy {
    #[serde(default)]
    pub version: i64,
    #[serde(default)]
    pub direct_domains: Vec<String>,
    #[serde(default)]
    pub proxy_domains: Vec<String>,
    #[serde(default)]
    pub block_domains: Vec<String>,
}

/// Official SagerNet `.srs` rule-set tags for each business pack.
fn business_pack_rule_set_tags(packs: &[String]) -> Vec<&'static str> {
    let mut tags: Vec<&'static str> = Vec::new();
    for p in packs {
        let items: &[&'static str] = match p.trim().to_lowercase().as_str() {
            "ecommerce" => &[
                "geosite-amazon",
                "geosite-tiktok",
                "geosite-shopify",
                "geosite-ebay",
                "geosite-paypal",
                "geosite-stripe",
            ],
            "ai" => &[
                "geosite-google",
                "geosite-openai",
                "geosite-anthropic",
                "geosite-github",
                "geosite-cloudflare",
                "geosite-aws",
            ],
            _ => &[],
        };
        for tag in items {
            if !tags.contains(tag) {
                tags.push(tag);
            }
        }
    }
    tags
}

/// Supplemental domains not covered by individual SagerNet geosite packs.
fn supplemental_business_domains(packs: &[String]) -> Vec<String> {
    let mut domains = Vec::new();
    for p in packs {
        let items: &[&str] = match p.trim().to_lowercase().as_str() {
            "ecommerce" => &["shopee.com", "tiktokshop.com", "byteoversea.com"],
            "ai" => &[
                "cursor.sh",
                "cursor.com",
                "ipinfo.io",
                "ifconfig.me",
                "recaptcha.net",
                "hcaptcha.com",
            ],
            _ => &[],
        };
        for item in items {
            let s = (*item).to_string();
            if !domains.contains(&s) {
                domains.push(s);
            }
        }
    }
    domains
}

/// Fallback static domains if `.srs` files are absent from rules_dir.
fn fallback_business_domains(packs: &[String]) -> Vec<String> {
    let mut domains = supplemental_business_domains(packs);
    for p in packs {
        let items: &[&str] = match p.trim().to_lowercase().as_str() {
            "ecommerce" => &[
                "amazon.com",
                "sellercentral.amazon.com",
                "tiktok.com",
                "shopify.com",
                "ebay.com",
                "paypal.com",
                "stripe.com",
            ],
            "ai" => &[
                "openai.com",
                "chatgpt.com",
                "anthropic.com",
                "claude.ai",
                "github.com",
                "google.com",
                "googleapis.com",
                "gstatic.com",
                "gmail.com",
                "cloudflare.com",
            ],
            _ => &[],
        };
        for item in items {
            let s = (*item).to_string();
            if !domains.contains(&s) {
                domains.push(s);
            }
        }
    }
    domains
}

/// Split "host:port" into (host, port).
pub fn parse_endpoint(endpoint: &str) -> Result<(String, u16), String> {
    let trimmed = endpoint.trim();
    let (host, port_str) = trimmed
        .rsplit_once(':')
        .ok_or_else(|| format!("invalid endpoint (missing port): {trimmed}"))?;
    let host = host.trim_matches(|c| c == '[' || c == ']').to_string();
    if host.is_empty() {
        return Err(format!("invalid endpoint (empty host): {trimmed}"));
    }
    let port: u16 = port_str
        .parse()
        .map_err(|_| format!("invalid endpoint port: {trimmed}"))?;
    Ok((host, port))
}

fn register_local_srs(rules_dir: Option<&Path>, tag: &str, rule_sets: &mut Vec<Value>) -> bool {
    let Some(dir) = rules_dir else {
        return false;
    };
    let path = dir.join(format!("{tag}.srs"));
    if !path.exists() {
        return false;
    }
    rule_sets.push(json!({
        "type": "local",
        "tag": tag,
        "format": "binary",
        "path": path.to_string_lossy().to_string()
    }));
    true
}

/// Render a platform-agnostic ConnectContract + EnterprisePolicy into a Windows
/// sing-box v1.14.6 TUN configuration:
/// - `stack: "gvisor"` (immune to Windows Firewall / corporate zero-trust TCP loopback interception)
/// - Option 1 RealIP + tunnel UDP `dns-remote` (1.1.1.1 via wireguard-exit, zero DNS leak, native ping/OBS)
/// - Local SagerNet `.srs` binary rule-sets (`geoip-cn`, `geosite-cn`, and business packs)
/// - `dns-local` for LAN/corporate suffixes (`.local`, `.lan`, `.internal`, `.corp`) & enterprise `directDomains`
/// - Strict Kill Switch (`final: "wireguard-exit"` with no direct fallback)
pub fn render_windows_singbox_config(
    contract: &ConnectContract,
    policy: &EnterprisePolicy,
    control_plane_host: Option<&str>,
    log_output_path: Option<&str>,
    rules_dir: Option<&Path>,
) -> Result<Value, String> {
    let (server, server_port) = parse_endpoint(&contract.primary.endpoint)?;
    let mtu = if contract.primary.mtu == 0 {
        1280
    } else {
        contract.primary.mtu
    };

    // 1. Discover available local SagerNet `.srs` binary rule-sets.
    let mut rule_sets: Vec<Value> = Vec::new();
    let has_geosite_cn = register_local_srs(rules_dir, "geosite-cn", &mut rule_sets);
    let has_geoip_cn = register_local_srs(rules_dir, "geoip-cn", &mut rule_sets);

    let mut active_biz_rule_sets: Vec<String> = Vec::new();
    if contract.routing.mode == "whitelist_only" {
        for tag in business_pack_rule_set_tags(&contract.routing.business_packs) {
            if register_local_srs(rules_dir, tag, &mut rule_sets) {
                active_biz_rule_sets.push(tag.to_string());
            }
        }
    }

    // 2. Corporate / LAN local domains (resolved via physical NIC DHCP `dns-local` & routed `direct`).
    let mut local_domains: Vec<String> = vec![
        "local".into(),
        "lan".into(),
        "internal".into(),
        "corp".into(),
        "home.arpa".into(),
    ];
    for d in &policy.direct_domains {
        let d = d.trim().to_lowercase();
        if !d.is_empty() && !local_domains.contains(&d) {
            local_domains.push(d);
        }
    }
    if let Some(cp) = control_plane_host {
        let cp = cp.trim().to_lowercase();
        if !cp.is_empty() && cp.parse::<std::net::IpAddr>().is_err() && !local_domains.contains(&cp)
        {
            local_domains.push(cp);
        }
    }

    // Fallback domestic domains when geosite-cn.srs is not present.
    let fallback_cn_domains: Vec<String> = vec![
        "cn".into(),
        "weixin.qq.com".into(),
        "qq.com".into(),
        "dingtalk.com".into(),
        "feishu.cn".into(),
        "larkoffice.com".into(),
        "aliyun.com".into(),
        "aliyuncs.com".into(),
        "tencent.com".into(),
        "qcloud.com".into(),
        "baidu.com".into(),
    ];

    // 3. Bypass CIDRs (control-plane IP + NC IP + domestic DNS 223.5.5.5/32).
    let mut bypass_cidrs = contract.routing.bypass_cidrs.clone();
    if !bypass_cidrs.iter().any(|c| c == "223.5.5.5/32") {
        bypass_cidrs.push("223.5.5.5/32".into());
    }
    if let Some(cp) = control_plane_host {
        let cp = cp.trim();
        if let Ok(std::net::IpAddr::V4(v4)) = cp.parse::<std::net::IpAddr>() {
            let cidr = format!("{v4}/32");
            if !bypass_cidrs.contains(&cidr) {
                bypass_cidrs.push(cidr);
            }
        }
    }

    let block_domains: Vec<String> = policy
        .block_domains
        .iter()
        .map(|s| s.trim().to_lowercase())
        .filter(|s| !s.is_empty())
        .collect();

    let mut proxy_domains: Vec<String> = if contract.routing.mode == "whitelist_only" {
        if active_biz_rule_sets.is_empty() {
            fallback_business_domains(&contract.routing.business_packs)
        } else {
            supplemental_business_domains(&contract.routing.business_packs)
        }
    } else {
        Vec::new()
    };
    for s in &policy.proxy_domains {
        let d = s.trim().to_lowercase();
        if !d.is_empty() && !proxy_domains.contains(&d) {
            proxy_domains.push(d);
        }
    }

    // 4. Build DNS rules (exact priority order):
    //    (1) Enterprise blocklist -> reject
    //    (2) Corporate/LAN + custom directDomains -> dns-local
    //    (3) Business whitelist packs (.srs + proxyDomains) -> dns-remote (over wireguard-exit)
    //    (4) Domestic full domains (geosite-cn.srs / .cn) -> dns-direct (223.5.5.5)
    //    (5) In whitelist_only mode: unmatched overseas domains -> reject
    let mut dns_rules: Vec<Value> = Vec::new();
    if !block_domains.is_empty() {
        dns_rules.push(json!({
            "domain_suffix": block_domains,
            "action": "reject"
        }));
    }
    if contract.routing.mode != "global" && !local_domains.is_empty() {
        dns_rules.push(json!({
            "domain_suffix": local_domains,
            "server": "dns-local"
        }));
    }
    if !active_biz_rule_sets.is_empty() {
        dns_rules.push(json!({
            "rule_set": active_biz_rule_sets,
            "server": "dns-remote"
        }));
    }
    if !proxy_domains.is_empty() {
        dns_rules.push(json!({
            "domain_suffix": proxy_domains,
            "server": "dns-remote"
        }));
    }
    if contract.routing.mode != "global" {
        if has_geosite_cn {
            dns_rules.push(json!({
                "rule_set": ["geosite-cn"],
                "server": "dns-direct"
            }));
        } else {
            dns_rules.push(json!({
                "domain_suffix": fallback_cn_domains,
                "server": "dns-direct"
            }));
        }
    }
    if contract.routing.mode == "whitelist_only" {
        dns_rules.push(json!({
            "action": "reject"
        }));
    }

    // 5. Build Route rules (exact priority order):
    //    (1) sniff + hijack-dns
    //    (2) ip_is_private + bypassCidrs (control-plane, NC, 223.5.5.5/32) -> direct
    //    (3) WebRTC STUN block + enterprise blockDomains -> reject
    //    (4) Business whitelist packs (.srs + proxyDomains) -> wireguard-exit (HIGHER than CN direct!)
    //    (5) Domestic full direct (geosite-cn + geoip-cn + local/direct domains) -> direct
    //    (6) final -> wireguard-exit (Kill Switch locked)
    let mut route_rules: Vec<Value> = vec![
        json!({ "action": "sniff" }),
        json!({ "protocol": "dns", "action": "hijack-dns" }),
        json!({ "ip_is_private": true, "outbound": "direct" }),
    ];
    if !bypass_cidrs.is_empty() {
        route_rules.push(json!({
            "ip_cidr": bypass_cidrs,
            "outbound": "direct"
        }));
    }
    if contract.routing.block_webrtc_stun {
        route_rules.push(json!({
            "network": "udp",
            "port": [3478, 19302],
            "action": "reject"
        }));
    }
    if !block_domains.is_empty() {
        route_rules.push(json!({
            "domain_suffix": block_domains,
            "action": "reject"
        }));
    }
    if !active_biz_rule_sets.is_empty() {
        route_rules.push(json!({
            "rule_set": active_biz_rule_sets,
            "outbound": "wireguard-exit"
        }));
    }
    if !proxy_domains.is_empty() {
        route_rules.push(json!({
            "domain_suffix": proxy_domains,
            "outbound": "wireguard-exit"
        }));
    }
    if contract.routing.mode != "global" {
        let mut cn_rule_sets: Vec<&str> = Vec::new();
        if has_geosite_cn {
            cn_rule_sets.push("geosite-cn");
        }
        if has_geoip_cn {
            cn_rule_sets.push("geoip-cn");
        }
        if !cn_rule_sets.is_empty() {
            route_rules.push(json!({
                "rule_set": cn_rule_sets,
                "outbound": "direct"
            }));
        } else {
            route_rules.push(json!({
                "domain_suffix": fallback_cn_domains,
                "outbound": "direct"
            }));
        }
        if !local_domains.is_empty() {
            route_rules.push(json!({
                "domain_suffix": local_domains,
                "outbound": "direct"
            }));
        }
    }

    let log_section = match log_output_path {
        Some(p) if !p.trim().is_empty() => json!({
            "level": "debug",
            "output": p.trim(),
            "timestamp": true
        }),
        _ => json!({
            "level": "debug",
            "timestamp": true
        }),
    };

    let mut route_obj = json!({
        "auto_detect_interface": true,
        "default_domain_resolver": "dns-remote",
        "rules": route_rules,
        "final": "wireguard-exit"
    });
    if !rule_sets.is_empty() {
        route_obj["rule_set"] = Value::Array(rule_sets);
    }

    Ok(json!({
        "log": log_section,
        "dns": {
            "servers": [
                {
                    "type": "udp",
                    "tag": "dns-remote",
                    "server": "1.1.1.1",
                    "detour": "wireguard-exit"
                },
                {
                    "type": "udp",
                    "tag": "dns-direct",
                    "server": "223.5.5.5"
                },
                {
                    "type": "local",
                    "tag": "dns-local"
                }
            ],
            "rules": dns_rules,
            "final": "dns-remote",
            "strategy": "ipv4_only"
        },
        "inbounds": [
            {
                "type": "tun",
                "tag": "tun-in",
                "interface_name": "ugreen-tun",
                "address": ["172.19.0.1/30"],
                "mtu": mtu,
                "auto_route": true,
                "strict_route": true,
                "stack": "gvisor"
            }
        ],
        "endpoints": [
            {
                "type": "wireguard",
                "tag": "wireguard-exit",
                "mtu": mtu,
                "address": [contract.primary.client_address],
                "private_key": contract.primary.client_private_key,
                "peers": [
                    {
                        "address": server,
                        "port": server_port,
                        "public_key": contract.primary.server_public_key,
                        "allowed_ips": ["0.0.0.0/0"],
                        "persistent_keepalive_interval": 25
                    }
                ]
            }
        ],
        "outbounds": [
            {
                "type": "direct",
                "tag": "direct"
            }
        ],
        "route": route_obj
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn renders_local_srs_rule_sets_and_passes_singbox_114_check() {
        let contract = ConnectContract {
            exit_id: 1,
            exit_name: "美国1号店".into(),
            exit_type: "isp_proxy".into(),
            expected_exit_ip: "43.166.168.114".into(),
            primary: WireGuardConfig {
                kind: "wireguard".into(),
                endpoint: "120.79.1.10:51820".into(),
                server_public_key: "EzXMPRD2fstRfkM2LqS/Tcn0p7U8fnKzJTWVo7PowS4=".into(),
                client_private_key: "aHEVArL0flX+nRKvpuibRbl9PO1mKLXr1oFKQinAxy4=".into(),
                client_public_key: "aHEVArL0flX+nRKvpuibRbl9PO1mKLXr1oFKQinAxy4=".into(),
                client_address: "10.100.1.2/32".into(),
                mtu: 1280,
            },
            routing: RoutingConfig {
                mode: "whitelist_only".into(),
                business_packs: vec!["ecommerce".into(), "ai".into()],
                bypass_cidrs: vec!["120.79.1.10/32".into()],
                kill_switch: true,
                block_webrtc_stun: true,
            },
            policy_version: 2,
        };
        let policy = EnterprisePolicy {
            version: 2,
            direct_domains: vec!["ugreendc.com".into(), "erp.mycompany.cn".into()],
            proxy_domains: vec!["custom-supplier.example.com".into()],
            block_domains: vec!["youtube.com".into()],
        };

        let rules_dir = Path::new(r"D:\workspace\VPN\client\desktop\rules");
        let cfg = render_windows_singbox_config(
            &contract,
            &policy,
            Some("cp.example.com"),
            Some("C:\\Program Files\\UGREEN CONNECT\\logs\\sing-box.log"),
            Some(rules_dir),
        )
        .expect("render config");

        assert_eq!(cfg["inbounds"][0]["mtu"], 1280);
        assert_eq!(cfg["inbounds"][0]["stack"], "gvisor");
        assert_eq!(cfg["dns"]["servers"][2]["type"], "local");
        assert_eq!(cfg["route"]["final"], "wireguard-exit");

        let rule_sets = cfg["route"]["rule_set"].as_array().expect("rule_set array");
        assert!(rule_sets.len() >= 14, "expected 14 local .srs rule_sets, got {}", rule_sets.len());
        assert!(rule_sets.iter().any(|r| r["tag"] == "geoip-cn" && r["type"] == "local"));
        assert!(rule_sets.iter().any(|r| r["tag"] == "geosite-google" && r["type"] == "local"));

        // Verify business rule_set appears BEFORE geoip-cn / geosite-cn in route.rules!
        let rules = cfg["route"]["rules"].as_array().expect("route rules");
        let biz_idx = rules
            .iter()
            .position(|r| r["outbound"] == "wireguard-exit" && r["rule_set"].is_array())
            .expect("business rule_set route");
        let cn_idx = rules
            .iter()
            .position(|r| r["outbound"] == "direct" && r["rule_set"].is_array())
            .expect("cn rule_set route");
        assert!(biz_idx < cn_idx, "business rule_set must precede CN direct rule_set");

        // Run real `sing-box.exe check -c` with all 14 real .srs binary files!
        let sb = Path::new(r"D:\workspace\VPN\dist\windows-amd64\sing-box.exe");
        if sb.exists() {
            let tmp = std::env::temp_dir().join("ugreen-singbox-srs-check.json");
            let mut check_cfg = cfg.clone();
            check_cfg["log"] = json!({"level": "debug"});
            std::fs::write(&tmp, serde_json::to_string_pretty(&check_cfg).unwrap()).unwrap();
            let out = std::process::Command::new(sb)
                .arg("check")
                .arg("-c")
                .arg(&tmp)
                .output()
                .expect("run sing-box check");
            let _ = std::fs::remove_file(&tmp);
            assert!(
                out.status.success(),
                "sing-box check failed: {}",
                String::from_utf8_lossy(&out.stderr)
            );
        }
    }
}
