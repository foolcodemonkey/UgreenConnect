import { apiRequest, getControlUrl, setControlUrl, tauriInvoke } from "./api.js";

const state = {
  accessToken: "",
  refreshToken: "",
  expiresAtMs: 0,
  account: null,
  exits: [],
  selectedExitId: null,
  policy: { version: 0, directDomains: [], proxyDomains: [], blockDomains: [] },
  activeContract: null,
  connected: false,
  heartbeatTimer: 0,
};

const $ = (id) => document.getElementById(id);

function appendLog(msg) {
  const box = $("log-box");
  if (box) {
    const ts = new Date().toLocaleTimeString();
    box.textContent = `[${ts}] ${msg}\n` + box.textContent.slice(0, 6000);
  }
  tauriInvoke("write_client_log", { line: String(msg) }).catch(() => {});
}

function showAlert(msg) {
  const banner = $("alert-banner");
  if (!msg) {
    banner.classList.add("hidden");
    banner.textContent = "";
    return;
  }
  banner.textContent = msg;
  banner.classList.remove("hidden");
}

function showView(name) {
  $("login-view").classList.toggle("hidden", name !== "login");
  $("main-view").classList.toggle("hidden", name !== "main");
}

async function ensureFreshToken() {
  if (!state.refreshToken) return false;
  if (state.accessToken && Date.now() < state.expiresAtMs - 120_000) {
    return true;
  }
  const res = await apiRequest("/api/token/refresh", {
    method: "POST",
    body: { refreshToken: state.refreshToken, platform: "windows" },
  });
  if (res.ok && res.data?.accessToken) {
    state.accessToken = res.data.accessToken;
    state.refreshToken = res.data.refreshToken;
    state.expiresAtMs = Date.now() + (res.data.expireIn || 7200) * 1000;
    await tauriInvoke("save_refresh_token", { token: state.refreshToken }).catch(() => {});
    appendLog("会话 Token 自动续期成功");
    return true;
  }
  if (res.status === 401) {
    await forceDropSession("登录已失效或管理员已禁用账号，隧道已安全断开");
  }
  return false;
}

async function authedRequest(path, opts = {}) {
  await ensureFreshToken();
  let res = await apiRequest(path, { ...opts, token: state.accessToken });
  if (res.status === 401 && state.refreshToken) {
    const refreshed = await ensureFreshToken();
    if (refreshed) {
      res = await apiRequest(path, { ...opts, token: state.accessToken });
    }
  }
  return res;
}

async function forceDropSession(reason) {
  clearInterval(state.heartbeatTimer);
  state.heartbeatTimer = 0;
  // Critical safety rule: always stop sing-box data plane immediately on 401/kick/logout.
  await tauriInvoke("disconnect_tunnel").catch(() => {});
  await tauriInvoke("clear_refresh_token").catch(() => {});
  state.accessToken = "";
  state.refreshToken = "";
  state.connected = false;
  state.activeContract = null;
  updateConnectUI();
  showView("login");
  if (reason) {
    $("login-error").textContent = reason;
  }
}

async function syncPolicy() {
  const res = await authedRequest(`/api/policy?version=${state.policy.version || 0}`);
  if (!res.ok || !res.data) return;
  if (res.data.changed) {
    state.policy = {
      version: res.data.version,
      directDomains: res.data.directDomains || [],
      proxyDomains: res.data.proxyDomains || [],
      blockDomains: res.data.blockDomains || [],
    };
    appendLog(`同步企业策略 v${state.policy.version}（白名单 ${state.policy.directDomains.length} / 黑名单 ${state.policy.blockDomains.length}）`);
  }
  $("policy-badge").textContent = `策略版本: v${state.policy.version}`;
}

async function loadExits() {
  const res = await authedRequest("/api/exits");
  if (res.status === 401) {
    await forceDropSession("会话已失效，请重新登录");
    return;
  }
  if (!res.ok) {
    appendLog(`拉取出口列表失败: ${res.message}`);
    return;
  }
  state.exits = Array.isArray(res.data) ? res.data : [];

  // IP drift circuit breaker: if currently connected exit drifted, disconnect immediately!
  if (state.connected && state.activeContract) {
    const current = state.exits.find((e) => e.id === state.activeContract.exitId);
    if (current?.ipDrifted) {
      await tauriInvoke("disconnect_tunnel").catch(() => {});
      state.connected = false;
      updateConnectUI();
      showAlert(`安全熔断：出口「${current.name}」公网 IP 已变更（期望 ${current.expectedExitIp}，实际 ${current.reportedExitIp}），已自动断开连接以保护店铺防关联！`);
      appendLog("触发出口 IP 漂移熔断，已断开隧道");
    }
  }

  renderExits();
}

function renderExits() {
  const container = $("exit-list");
  container.innerHTML = "";
  if (state.exits.length === 0) {
    container.innerHTML = `<div class="muted">暂无已授权店铺出口，请联系管理员在控制中心分配。</div>`;
    $("connect-btn").disabled = true;
    return;
  }
  if (!state.selectedExitId || !state.exits.some((e) => e.id === state.selectedExitId)) {
    state.selectedExitId = state.exits[0].id;
  }
  for (const exit of state.exits) {
    const el = document.createElement("div");
    el.className = `exit-item${exit.id === state.selectedExitId ? " selected" : ""}`;
    const badge = exit.ipDrifted
      ? `<span class="pill pill-danger">IP 漂移告警</span>`
      : exit.nodeStatus === "online"
        ? `<span class="pill pill-safe">在线</span>`
        : `<span class="pill pill-warn">${exit.nodeStatus || "待注册"}</span>`;
    el.innerHTML = `
      <div class="exit-row">
        <span class="exit-name">${exit.name}</span>
        ${badge}
      </div>
      <div class="muted" style="margin-top:6px;">固定出口 IP: ${exit.expectedExitIp || "未绑定"} · 网段 ${exit.subnetCidr}</div>
    `;
    el.addEventListener("click", () => {
      if (state.connected) return;
      state.selectedExitId = exit.id;
      renderExits();
      updateConnectUI();
    });
    container.appendChild(el);
  }
  updateConnectUI();
}

function updateConnectUI() {
  const btn = $("connect-btn");
  const dot = $("conn-dot");
  const title = $("conn-title");
  const sub = $("conn-sub");
  const selected = state.exits.find((e) => e.id === state.selectedExitId);

  if (state.connected && state.activeContract) {
    dot.className = "status-dot online";
    title.textContent = `已连接：${state.activeContract.exitName}`;
    sub.textContent = `绑定出口 IP: ${state.activeContract.expectedExitIp} · 内网 ${state.activeContract.primary.clientAddress} · MTU 1280`;
    btn.textContent = "断开连接";
    btn.className = "btn danger large";
    btn.disabled = false;
  } else {
    dot.className = "status-dot offline";
    title.textContent = "未连接";
    sub.textContent = selected ? `已选店铺出口：${selected.name} (${selected.expectedExitIp || "待分配"})` : "请选择左侧店铺出口";
    btn.textContent = "连接所选出口";
    btn.className = "btn primary large";
    btn.disabled = !selected || Boolean(selected.ipDrifted);
  }
}

async function handleConnectToggle() {
  showAlert("");
  if (state.connected) {
    const prevExitId = state.activeContract?.exitId || 0;
    await tauriInvoke("disconnect_tunnel").catch(() => {});
    if (prevExitId && state.accessToken) {
      await authedRequest("/api/connect/disconnect", {
        method: "POST",
        body: { exitId: prevExitId, reason: "manual" },
      }).catch(() => {});
    }
    state.connected = false;
    state.activeContract = null;
    updateConnectUI();
    appendLog("已手动断开隧道并记录审计日志");
    await runDiagnostics();
    return;
  }

  const exitId = state.selectedExitId;
  if (!exitId) return;
  $("connect-btn").disabled = true;
  appendLog(`正在请求出口 #${exitId} 连接租约...`);

  const res = await authedRequest("/api/connect/lease", {
    method: "POST",
    body: { exitId, platform: "windows" },
  });
  if (res.status === 401) {
    await forceDropSession("登录已失效，请重新登录");
    return;
  }
  if (!res.ok) {
    showAlert(res.message || `获取连接租约失败 (code=${res.code})`);
    appendLog(`获取租约失败: ${res.message}`);
    updateConnectUI();
    return;
  }

  const contract = res.data;
  if (contract.policyVersion !== state.policy.version) {
    await syncPolicy();
  }

  try {
    const tunnelRes = await tauriInvoke("connect_tunnel", {
      contract,
      policy: state.policy,
      controlUrl: getControlUrl(),
    });
    if (tunnelRes === null) {
      appendLog("当前为浏览器预览模式（无 Tauri 运行时），已成功拉取 WireGuard 连接契约");
    } else {
      appendLog(`sing-box TUN 启动成功 (PID=${tunnelRes.pid})`);
    }
    state.activeContract = contract;
    state.connected = true;
    updateConnectUI();
    await runDiagnostics();
  } catch (err) {
    showAlert(`启动本地 sing-box 隧道失败: ${err}`);
    appendLog(`启动失败: ${err}`);
    updateConnectUI();
  }
}

function renderHop(id, hop) {
  const el = $(id);
  if (!el || !hop) return;
  el.className = `hop ${hop.status || "warn"}`;
  const ms = hop.latencyMs !== null && hop.latencyMs !== undefined ? ` · ${hop.latencyMs}ms` : "";
  el.querySelector(".hop-title").textContent = `${hop.name}${ms}`;
  el.querySelector(".hop-detail").textContent = hop.detail || "";
}

async function runDiagnostics() {
  const selected = state.exits.find((e) => e.id === state.selectedExitId);
  const report = await tauriInvoke("run_diagnostics", {
    controlUrl: getControlUrl(),
    ncEndpoint: state.activeContract?.primary?.endpoint || null,
    expectedExitIp: state.activeContract?.expectedExitIp || selected?.expectedExitIp || null,
  }).catch(() => null);
  if (!report) return;
  renderHop("hop-local", report.localNetwork);
  renderHop("hop-nc", report.domesticNc);
  renderHop("hop-exit", report.overseasExit);
}

function startHeartbeat() {
  clearInterval(state.heartbeatTimer);
  state.heartbeatTimer = setInterval(async () => {
    if (!state.accessToken) return;
    await ensureFreshToken();
    const beat = await apiRequest("/api/heartbeat", { method: "HEAD", token: state.accessToken });
    // Resilience rule: NEVER disconnect active tunnel on network jitter (status=0) or 5xx.
    // ONLY disconnect on explicit 401 (user kicked/disabled/password changed).
    if (beat.status === 401) {
      await forceDropSession("您的账号已被管理员踢下线或会话失效，已自动断开隧道");
      return;
    }
    if (beat.ok) {
      await loadExits();
      await syncPolicy();
    }
  }, 60_000);
}

async function enterMainSession() {
  const acc = await authedRequest("/api/account");
  if (!acc.ok) {
    await forceDropSession(acc.message || "获取账号信息失败");
    return;
  }
  state.account = acc.data;
  $("user-display").textContent = `${acc.data.accountName} (${acc.data.role})`;
  showView("main");
  await Promise.all([loadExits(), syncPolicy()]);
  startHeartbeat();
  await runDiagnostics();
}

$("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("login-error").textContent = "";
  const url = $("control-url").value.trim();
  const username = $("username").value.trim();
  const password = $("password").value;
  setControlUrl(url);

  $("login-btn").disabled = true;
  try {
    const res = await apiRequest("/api/login", {
      method: "POST",
      body: { username, password, platform: "windows" },
    });
    if (!res.ok) {
      $("login-error").textContent = res.message || "登录失败";
      return;
    }
    $("password").value = "";
    state.accessToken = res.data.accessToken;
    state.refreshToken = res.data.refreshToken;
    state.expiresAtMs = Date.now() + (res.data.expireIn || 7200) * 1000;
    await tauriInvoke("save_refresh_token", { token: state.refreshToken }).catch(() => {});
    appendLog(`登录成功: ${username}`);
    await enterMainSession();
  } finally {
    $("login-btn").disabled = false;
  }
});

$("connect-btn").addEventListener("click", handleConnectToggle);
$("refresh-exits-btn").addEventListener("click", loadExits);
$("diag-btn").addEventListener("click", runDiagnostics);
$("logout-btn").addEventListener("click", async () => {
  if (state.accessToken) {
    await apiRequest("/api/logout", { method: "POST", token: state.accessToken, body: {} });
  }
  await forceDropSession("");
});

async function bootstrap() {
  $("control-url").value = getControlUrl();
  // Try restoring session via DPAPI-encrypted refreshToken (never plaintext password).
  const savedRefresh = await tauriInvoke("load_refresh_token").catch(() => null);
  if (savedRefresh) {
    state.refreshToken = savedRefresh;
    if (await ensureFreshToken()) {
      await enterMainSession();
      return;
    }
  }
  showView("login");
}

bootstrap();
