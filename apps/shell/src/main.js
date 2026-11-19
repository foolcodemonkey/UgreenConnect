import { STRINGS } from "./strings.js";
import { SHELL } from "./shell-size.js";

const state = {
  lang: "zh",
  account: "",
  page: "connection",
  version: "0.1.0",
  serverName: "",
};

const $ = (id) => document.getElementById(id);
const text = (key) => STRINGS[state.lang][key];

function applyText() {
  document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
  document.querySelectorAll("[data-i18n]").forEach((node) => {
    node.textContent = text(node.dataset.i18n);
  });
  $("username").placeholder = text("usernamePh");
  $("password").placeholder = text("passwordPh");
  $("old-password").placeholder = text("oldPasswordPh");
  $("new-password").placeholder = text("newPasswordPh");
  $("confirm-password").placeholder = text("confirmPasswordPh");
  $("connect-label").textContent = text("connect");
  $("device-title").textContent = state.serverName || text("emptyDevice");
  $("user-name").textContent = state.account || text("user");
  $("account-name").textContent = state.account || text("user");
  $("version").textContent = state.version || text("versionLoading");
  $("language").setAttribute("aria-pressed", String(state.lang === "zh"));
  document.title = $("main-shell").hidden ? text("loginTitle") : text("mainTitle");
}

async function shellCall(command, args) {
  try {
    const { invoke } = await import("@tauri-apps/api/core");
    return await invoke(command, args);
  } catch {
    return null;
  }
}

async function windowCall(method) {
  try {
    const { getCurrentWindow } = await import("@tauri-apps/api/window");
    await getCurrentWindow()[method]();
  } catch {
    /* browser preview has no native window */
  }
}

async function showShell(mode) {
  $("login-shell").hidden = mode !== "login";
  $("main-shell").hidden = mode !== "main";
  await shellCall("set_shell", { mode });
  applyText();
}

function showPage(name) {
  state.page = name;
  document.querySelectorAll(".page").forEach((page) => page.classList.remove("show"));
  $(`page-${name}`).classList.add("show");
  document.querySelectorAll(".nav-item").forEach((item) => {
    item.classList.toggle("active", item.dataset.page === name);
  });
}

function openDetail(kind) {
  const titleKey = kind;
  const bodyKey = `${kind}Body`;
  $("detail-title").textContent = text(titleKey);
  $("detail-body").textContent = text(bodyKey);
  showPage("detail");
}

document.querySelectorAll("[data-action]").forEach((button) => {
  button.addEventListener("click", () => windowCall(button.dataset.action));
});

$("login-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const username = $("username").value.trim();
  const password = $("password").value;
  if (!username || !password) {
    $("login-message").textContent = text("emptyCredentials");
    return;
  }
  state.account = username;
  $("login-message").textContent = "";
  showPage("connection");
  await showShell("main");
});

document.querySelectorAll(".nav-item").forEach((item) => {
  item.addEventListener("click", () => showPage(item.dataset.page));
});

function showServerList(open) {
  $("server-list").hidden = !open;
  document.querySelector(".connection-main").hidden = open;
}

$("open-servers").addEventListener("click", () => showServerList(true));
$("close-servers").addEventListener("click", () => showServerList(false));

$("page-password").addEventListener("submit", (event) => {
  event.preventDefault();
  const oldPassword = $("old-password").value;
  const newPassword = $("new-password").value;
  const confirmPassword = $("confirm-password").value;
  const message = $("password-message");
  if (!oldPassword || !newPassword || !confirmPassword) {
    message.textContent = text("incomplete");
    return;
  }
  if (newPassword !== confirmPassword) {
    message.textContent = text("mismatch");
    return;
  }
  // shortcut: form is only checked here; the control channel will submit it later
  message.textContent = "";
});

$("language").addEventListener("click", () => {
  state.lang = state.lang === "zh" ? "en" : "zh";
  applyText();
});

document.querySelectorAll("[data-detail]").forEach((button) => {
  button.addEventListener("click", () => openDetail(button.dataset.detail));
});
$("detail-back").addEventListener("click", () => showPage("settings"));

$("logout").addEventListener("click", () => {
  $("logout-dialog").hidden = false;
});
$("logout-cancel").addEventListener("click", () => {
  $("logout-dialog").hidden = true;
});
$("logout-ok").addEventListener("click", async () => {
  $("logout-dialog").hidden = true;
  state.account = "";
  $("password").value = "";
  await showShell("login");
});

applyText();
shellCall("app_version").then((version) => {
  if (version) {
    state.version = version;
    applyText();
  }
});

export { SHELL };
