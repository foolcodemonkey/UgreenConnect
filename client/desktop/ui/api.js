const CONTROL_URL_KEY = "ugreen_control_url";

export function getControlUrl() {
  return (localStorage.getItem(CONTROL_URL_KEY) || "https://127.0.0.1:8080").replace(/\/+$/, "");
}

export function setControlUrl(url) {
  localStorage.setItem(CONTROL_URL_KEY, String(url || "").trim().replace(/\/+$/, ""));
}

export async function tauriInvoke(cmd, args = {}) {
  const invoke = window.__TAURI__?.core?.invoke;
  if (!invoke) {
    return null;
  }
  return await invoke(cmd, args);
}

export async function apiRequest(path, { method = "GET", token = "", body } = {}) {
  const headers = {};
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  let response;
  try {
    response = await fetch(getControlUrl() + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    return { ok: false, status: 0, code: -1, message: "网络连接失败" };
  }

  if (method === "HEAD") {
    const codeHeader = response.headers.get("code");
    const code = codeHeader === null ? (response.ok ? 0 : response.status) : Number(codeHeader);
    return {
      ok: response.status === 200 && code === 0,
      status: response.status,
      code,
      message: response.headers.get("message") || "",
    };
  }

  let payload = {};
  try {
    payload = await response.json();
  } catch {
    payload = {};
  }
  return {
    ok: response.ok && payload.code === 0,
    status: response.status,
    code: payload.code ?? response.status,
    message: payload.message || "",
    data: payload.data,
  };
}
