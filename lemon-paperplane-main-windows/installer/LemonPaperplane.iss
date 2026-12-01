; LemonPaperplane Windows 安装包（Inno Setup 6）。由 package.ps1 调用：
;   ISCC /DAppVersion=0.1.0 /DArch=x64|arm64 /DSourceDir=<已整理好的安装目录> /O<输出目录> LemonPaperplane.iss
; 装到当前用户（%LOCALAPPDATA%\Programs\LemonPaperplane），不需要管理员权限。

#ifndef AppVersion
  #define AppVersion "0.1.0"
#endif
#ifndef Arch
  #define Arch "x64"
#endif
#ifndef SourceDir
  #error 需要 /DSourceDir=<安装目录>
#endif

[Setup]
AppId={{6E0B8E2A-2F4C-4B53-9A8D-5C1E7F3A9B21}
AppName=LemonPaperplane
AppVersion={#AppVersion}
AppVerName=LemonPaperplane {#AppVersion}
AppPublisher=LemonIT
AppPublisherURL=https://github.com/lemon-paperplane
AppSupportURL=https://github.com/lemon-paperplane/lemon-paperplane-main
VersionInfoVersion={#AppVersion}
; 0.1 时代装在「Lemon Paperplane」（带空格）。改名后升级装到同级的「LemonPaperplane」，装完删掉旧目录；
; 用户自选的其他目录照旧沿用（GetInstallDir）。
DefaultDirName={code:GetInstallDir}
UsePreviousAppDir=no
DisableProgramGroupPage=yes
DisableDirPage=auto
PrivilegesRequired=lowest
OutputBaseFilename=LemonPaperplane-{#AppVersion}-windows-{#Arch}-setup
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern
SetupIconFile=..\LemonPaperplane\Resources\app.ico
UninstallDisplayIcon={app}\LemonPaperplane.exe
UninstallDisplayName={cm:AppDisplayName}
; ConPTY（终端）从 Windows 10 1809 起才有
MinVersion=10.0.17763
#if Arch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#else
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#endif
CloseApplications=yes
RestartApplications=no
ShowLanguageDialog=auto
LanguageDetectionMethod=uilanguage

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
Name: "zh"; MessagesFile: "ChineseSimplified.isl"

[CustomMessages]
en.AppDisplayName=LemonPaperplane
zh.AppDisplayName=LemonPaperplane

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[InstallDelete]
; 内置插件、离线商店、编辑器网页每次整份替换（旧版本多出来的文件不能留下）
Type: filesandordirs; Name: "{app}\plugins"
Type: filesandordirs; Name: "{app}\store"
Type: filesandordirs; Name: "{app}\editor"
Type: filesandordirs; Name: "{app}\runtimes"
; 改名前的快捷方式（开始菜单 / 桌面，中英文两种名字）
Type: files; Name: "{autoprograms}\Lemon Paperplane.lnk"
Type: files; Name: "{autoprograms}\柠檬纸飞机.lnk"
Type: files; Name: "{autodesktop}\Lemon Paperplane.lnk"
Type: files; Name: "{autodesktop}\柠檬纸飞机.lnk"

[Files]
Source: "{#SourceDir}\*"; DestDir: "{app}"; Flags: recursesubdirs createallsubdirs ignoreversion

[Icons]
Name: "{autoprograms}\{cm:AppDisplayName}"; Filename: "{app}\LemonPaperplane.exe"
Name: "{autodesktop}\{cm:AppDisplayName}"; Filename: "{app}\LemonPaperplane.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\LemonPaperplane.exe"; Description: "{cm:LaunchProgram,{cm:AppDisplayName}}"; Flags: nowait postinstall skipifsilent

[UninstallRun]
; 先停掉后台服务和正在运行的工程，再关掉托盘里的界面
Filename: "{app}\paperplane.exe"; Parameters: "shutdown"; Flags: runhidden waituntilterminated; RunOnceId: "StopDaemon"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM LemonPaperplane.exe"; Flags: runhidden waituntilterminated; RunOnceId: "CloseUI"

[Code]
const
  UninstallKey = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{6E0B8E2A-2F4C-4B53-9A8D-5C1E7F3A9B21}_is1';
  OldDirName = 'Lemon Paperplane';

// 上一次安装的目录（没装过为空）
function PreviousDir(): String;
begin
  if not RegQueryStringValue(HKCU, UninstallKey, 'Inno Setup: App Path', Result) then
    Result := '';
end;

// 改名前的默认目录：它要换成同级的新目录，并在安装完成后删掉
function IsOldDefaultDir(Dir: String): Boolean;
begin
  Result := (Dir <> '') and (CompareText(ExtractFileName(RemoveBackslashUnlessRoot(Dir)), OldDirName) = 0);
end;

function GetInstallDir(Param: String): String;
var
  Prev: String;
begin
  Prev := PreviousDir();
  if Prev = '' then
    Result := ExpandConstant('{autopf}\LemonPaperplane')
  else if IsOldDefaultDir(Prev) then
    Result := AddBackslash(ExtractFileDir(RemoveBackslashUnlessRoot(Prev))) + 'LemonPaperplane'
  else
    Result := Prev;
end;

procedure StopDaemonIn(Dir: String);
var
  Code: Integer;
  Exe: String;
begin
  Exe := AddBackslash(Dir) + 'paperplane.exe';
  if FileExists(Exe) then
    Exec(Exe, 'shutdown', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

// 升级前停掉旧版本的后台服务（它在用安装目录里的 paperplane.exe 和插件程序）；
// 旧版本装在改名前的目录时，那边的服务和界面也要停掉，否则旧目录删不掉
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
  Prev: String;
begin
  Result := '';
  StopDaemonIn(ExpandConstant('{app}'));
  Prev := PreviousDir();
  if IsOldDefaultDir(Prev) and (CompareText(Prev, ExpandConstant('{app}')) <> 0) then
  begin
    StopDaemonIn(Prev);
    Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM LemonPaperplane.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Prev: String;
begin
  if CurStep = ssInstall then
  begin
    // 新安装会覆盖卸载信息，先记下旧目录
    Prev := PreviousDir();
    if IsOldDefaultDir(Prev) and (CompareText(Prev, ExpandConstant('{app}')) <> 0) then
      SetIniString('migrate', 'old', Prev, ExpandConstant('{tmp}\migrate.ini'));
  end;
  if CurStep = ssPostInstall then
  begin
    Prev := GetIniString('migrate', 'old', '', ExpandConstant('{tmp}\migrate.ini'));
    if (Prev <> '') and DirExists(Prev) then
      DelTree(Prev, True, True, True);
  end;
end;
