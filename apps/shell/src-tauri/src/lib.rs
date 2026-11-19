use tauri::{LogicalSize, Manager, Size, WebviewWindow};

#[tauri::command]
fn set_shell(window: WebviewWindow, mode: String) -> Result<(), String> {
    let (width, height, title) = match mode.as_str() {
        "login" => (366.0, 510.0, "UGREEN CONNECT 登录"),
        "main" => (816.0, 557.0, "UGREEN CONNECT"),
        _ => return Err("unknown shell".into()),
    };
    window
        .set_title(title)
        .map_err(|err| err.to_string())?;
    window
        .set_size(Size::Logical(LogicalSize::new(width, height)))
        .map_err(|err| err.to_string())?;
    window.center().map_err(|err| err.to_string())?;
    Ok(())
}

#[tauri::command]
fn app_version(app: tauri::AppHandle) -> String {
    app.package_info().version.to_string()
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![set_shell, app_version])
        .setup(|app| {
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.set_size(Size::Logical(LogicalSize::new(366.0, 510.0)));
                let _ = window.center();
            }
            Ok(())
        })
        .run(tauri::generate_context!())
        .expect("error while running UgreenConnect shell");
}
