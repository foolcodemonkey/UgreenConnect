#define MyAppName "UGREEN CONNECT"
#define MyAppVersion "0.2.0-debug"
#define MyAppPublisher "UGREEN CONNECT"
#define MyAppExeName "ugreen-connect-desktop.exe"

[Setup]
AppId={{8D6B4A7E-4B1B-4C5E-A982-1E3D2F6C5A11}
AppName={#MyAppName} (Debug)
AppVersion={#MyAppVersion}
AppPublisher={#MyAppPublisher}
DefaultDirName={autopf}\UGREEN CONNECT
DefaultGroupName={#MyAppName}
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\dist\installer
OutputBaseFilename=UGREEN-CONNECT-0.2.0-Debug-Setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
SetupIconFile=..\client\desktop\src-tauri\icons\icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Additional icons:"; Flags: checkedonce

[Dirs]
; Create logs and runtime directories inside installation directory with Users-Modify permissions
Name: "{app}\logs"; Permissions: users-modify
Name: "{app}\runtime"; Permissions: users-modify

[Files]
; Debug build binaries + sing-box engine + local SagerNet .srs rule-sets
Source: "..\client\desktop\src-tauri\target\debug\ugreen-connect-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\client\desktop\src-tauri\target\debug\ugreen-daemon.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\src.7z\sing-box\sing-box-1.14.6-windows-amd64\sing-box.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\src.7z\sing-box\sing-box-1.14.6-windows-amd64\libcronet.dll"; DestDir: "{app}"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\client\desktop\rules\*.srs"; DestDir: "{app}\rules"; Flags: ignoreversion

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\Logs Directory"; Filename: "{app}\logs"
Name: "{group}\Uninstall {#MyAppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Description: "Launch {#MyAppName}"; Flags: nowait postinstall skipifsilent
