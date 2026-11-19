; UgreenConnect Windows installer
; Receives:
;   /DStagingDir=<release\.installer-staging>
;   /DPackageDir=<output dir>

#ifndef MyAppVersion
  #define MyAppVersion "1.0.0.0"
#endif

#ifndef StagingDir
  #define StagingDir "..\output\release\windows\.installer-staging"
#endif

#ifndef PackageDir
  #define PackageDir "..\package"
#endif

#ifndef DefaultEnvironment
  #define DefaultEnvironment "test"
#endif

#ifndef DefaultLogLevel
  #define DefaultLogLevel "info"
#endif

#define MyAppName "UgreenConnect"
#define MyAppPublisher "UgreenConnect"
#define MyAppExeName "UgreenConnectUI.exe"
#define MyHostExeName "UgreenConnectHost.exe"
#define MyAppId "{{D0D2A6C0-7FD9-4D4B-AB52-9A9A4D1F5F31}"

#include "version.iss.inc"

[Setup]
AppId={#MyAppId}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppVersion}
AppPublisher={#MyAppPublisher}
DefaultDirName={autopf}\UgreenConnect
DefaultGroupName={#MyAppName}
UsePreviousAppDir=yes
DisableProgramGroupPage=yes
UninstallDisplayIcon={app}\{#MyAppExeName}
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
PrivilegesRequired=admin
WizardStyle=modern
Compression=lzma2
SolidCompression=yes
OutputDir={#PackageDir}
OutputBaseFilename=UgreenConnect_Setup_{#MyAppVersion}
SetupIconFile=..\UgreenConnectUI\Assets\AppIcon.ico
VersionInfoVersion={#MyAppVersion}
VersionInfoTextVersion={#MyAppVersion}
CloseApplications=yes
RestartApplications=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
Source: "{#StagingDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Registry]
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "InstallVersion"; ValueData: "{#MyAppVersion}"; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "InstallPath"; ValueData: "{app}"; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "InstallChannel"; ValueData: "stable"; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "InstalledAtUtc"; ValueData: "{code:GetInstallTimestamp}"; Check: ShouldWriteInstalledAt; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "UpdatedAtUtc"; ValueData: "{code:GetInstallTimestamp}"; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "SelectedEnvironment"; ValueData: "{#DefaultEnvironment}"; Check: ShouldWriteSelectedEnvironment; Flags: uninsdeletekey
Root: HKLM64; Subkey: "Software\UgreenConnect"; ValueType: string; ValueName: "LogLevel"; ValueData: "{#DefaultLogLevel}"; Check: ShouldWriteLogLevel; Flags: uninsdeletekey

[Icons]
Name: "{autoprograms}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; IconFilename: "{app}\{#MyAppExeName}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon; IconFilename: "{app}\{#MyAppExeName}"

[Run]
Filename: "{app}\{#MyHostExeName}"; Parameters: "-service install -service-name UgreenConnectHost -service-display-name ""UgreenConnect Host"" -service-description ""UgreenConnect host supervisor service"" -core-bin ""{app}\UgreenConnectCore.exe"" -home-dir ""{app}"" -config ""{app}\config\config.yaml"" -runtime-dir ""{app}\app\runtime"" -log-dir ""{app}\app\runtime\logs"" -environment-config ""{app}\config\windows-environments.json"" -glx-data-payload-mode flow_over_l3 -host-api 127.0.0.1:19090 -business-api-base-url http://app.v4.oceanbluecloud.com -ctrl-api-base-url http://ctrl.v4.oceanbluecloud.com -mqtt-gateway-base-url http://127.0.0.1:18092 -mqtt-gateway-embedded -mqtt-gateway-autostart -mqtt-gateway-config ""{app}\config\mqtt-gateway.json"""; Flags: runhidden waituntilterminated; StatusMsg: "Installing UgreenConnect Host service..."
Filename: "{app}\{#MyAppExeName}"; Description: "Launch UgreenConnect"; Flags: nowait postinstall skipifsilent unchecked

[UninstallRun]
Filename: "{app}\{#MyHostExeName}"; Parameters: "-service stop -service-name UgreenConnectHost -home-dir ""{app}"" -runtime-dir ""{app}\app\runtime"" -log-dir ""{app}\app\runtime\logs"" -core-bin ""{app}\UgreenConnectCore.exe"""; Flags: runhidden waituntilterminated skipifdoesntexist
Filename: "{app}\{#MyHostExeName}"; Parameters: "-service uninstall -service-name UgreenConnectHost -home-dir ""{app}"" -runtime-dir ""{app}\app\runtime"" -log-dir ""{app}\app\runtime\logs"" -core-bin ""{app}\UgreenConnectCore.exe"""; Flags: runhidden waituntilterminated skipifdoesntexist
Filename: "{cmd}"; Parameters: "/C taskkill /F /IM UgreenConnectUI.exe /T >nul 2>&1"; Flags: runhidden waituntilterminated
Filename: "{cmd}"; Parameters: "/C taskkill /F /IM UgreenConnectHost.exe /T >nul 2>&1"; Flags: runhidden waituntilterminated
Filename: "{cmd}"; Parameters: "/C taskkill /F /IM UgreenConnectCore.exe /T >nul 2>&1"; Flags: runhidden waituntilterminated

[Code]
function RunQuiet(const FileName, Params, WorkingDir: string): Integer;
var
  ResultCode: Integer;
begin
  if Exec(FileName, Params, WorkingDir, SW_HIDE, ewWaitUntilTerminated, ResultCode) then
    Result := ResultCode
  else
    Result := -1;
end;

function GetInstallTimestamp(Param: String): String;
begin
  Result := GetDateTimeString('yyyy-mm-dd"T"hh:nn:ss"Z"', '-', ':');
end;

function ShouldWriteInstalledAt(): Boolean;
begin
  Result := not RegValueExists(HKLM64, 'Software\UgreenConnect', 'InstalledAtUtc');
end;

function ShouldWriteSelectedEnvironment(): Boolean;
begin
  Result := not RegValueExists(HKLM64, 'Software\UgreenConnect', 'SelectedEnvironment');
end;

function ShouldWriteLogLevel(): Boolean;
begin
  Result := not RegValueExists(HKLM64, 'Software\UgreenConnect', 'LogLevel');
end;

function ReadVersionPart(var Version: String; var Value: Integer): Boolean;
var
  Dot: Integer;
  Part: String;
begin
  Dot := Pos('.', Version);
  if Dot > 0 then
  begin
    Part := Copy(Version, 1, Dot - 1);
    Delete(Version, 1, Dot);
  end
  else
  begin
    Part := Version;
    Version := '';
  end;

  if Part = '' then
  begin
    Value := 0;
    Result := True;
    Exit;
  end;

  Value := StrToIntDef(Part, -1);
  Result := Value >= 0;
end;

function CompareVersionStrings(Left, Right: String; var Valid: Boolean): Integer;
var
  I: Integer;
  LPart: Integer;
  RPart: Integer;
begin
  Valid := True;
  if (Length(Left) > 0) and ((Left[1] = 'v') or (Left[1] = 'V')) then
    Delete(Left, 1, 1);
  if (Length(Right) > 0) and ((Right[1] = 'v') or (Right[1] = 'V')) then
    Delete(Right, 1, 1);

  for I := 1 to 4 do
  begin
    if not ReadVersionPart(Left, LPart) then
    begin
      Valid := False;
      Result := 0;
      Exit;
    end;
    if not ReadVersionPart(Right, RPart) then
    begin
      Valid := False;
      Result := 0;
      Exit;
    end;
    if LPart > RPart then
    begin
      Result := 1;
      Exit;
    end;
    if LPart < RPart then
    begin
      Result := -1;
      Exit;
    end;
  end;

  if (Left <> '') or (Right <> '') then
  begin
    Valid := False;
    Result := 0;
    Exit;
  end;

  Result := 0;
end;

function InitializeSetup(): Boolean;
var
  ExistingVersion: String;
  Valid: Boolean;
  CompareResult: Integer;
begin
  Result := True;
  if not RegQueryStringValue(HKLM64, 'Software\UgreenConnect', 'InstallVersion', ExistingVersion) then
    Exit;
  ExistingVersion := Trim(ExistingVersion);
  if ExistingVersion = '' then
    Exit;

  CompareResult := CompareVersionStrings('{#MyAppVersion}', ExistingVersion, Valid);
  if not Valid then
  begin
    MsgBox('UgreenConnect is already installed, but the installed version metadata is invalid: ' + ExistingVersion + #13#10 +
      'Please uninstall or repair the existing installation before continuing.', mbError, MB_OK);
    Result := False;
    Exit;
  end;

  if CompareResult < 0 then
  begin
    MsgBox('This UgreenConnect installer version ({#MyAppVersion}) is older than the installed version (' + ExistingVersion + '). Downgrade is not allowed.', mbError, MB_OK);
    Result := False;
    Exit;
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  AppDir: string;
  HostExe: string;
begin
  Result := '';
  NeedsRestart := False;

  RunQuiet(ExpandConstant('{cmd}'), '/C taskkill /F /IM UgreenConnectUI.exe /T >nul 2>&1', '');
  RunQuiet(ExpandConstant('{cmd}'), '/C taskkill /F /IM UgreenConnectHost.exe /T >nul 2>&1', '');
  RunQuiet(ExpandConstant('{cmd}'), '/C taskkill /F /IM UgreenConnectCore.exe /T >nul 2>&1', '');

  AppDir := ExpandConstant('{app}');
  HostExe := AddBackslash(AppDir) + '{#MyHostExeName}';
  if FileExists(HostExe) then
  begin
    RunQuiet(HostExe, '-service stop', AppDir);
    RunQuiet(HostExe, '-service uninstall', AppDir);
  end;
end;
