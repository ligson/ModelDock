#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef SourceDir
  #define SourceDir "."
#endif
#ifndef OutputDir
  #define OutputDir "."
#endif

#define ProductName "ModelDock"
#define PublisherName "ModelDock"
#define AppExeName "modeldock-desktop.exe"

[Setup]
AppId={{A1E6D4D1-6EA9-4A34-9A72-5A4B5C3F21E8}}
AppName={#ProductName}
AppVersion={#AppVersion}
AppVerName={#ProductName} {#AppVersion}
AppPublisher={#PublisherName}
DefaultDirName={localappdata}\ModelDock
DefaultGroupName={#ProductName}
DisableProgramGroupPage=no
PrivilegesRequired=lowest
OutputDir={#OutputDir}
OutputBaseFilename=modeldock-setup-{#AppVersion}-windows-amd64
SetupIconFile={#SourceDir}\modeldock.ico
UninstallDisplayIcon={app}\{#AppExeName}
Compression=lzma2
SolidCompression=yes
ArchitecturesInstallIn64BitMode=x64compatible
WizardStyle=modern
CloseApplications=yes
RestartApplications=no
ChangesAssociations=no

[Languages]
Name: "chinesesimplified"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "快捷方式："; Flags: unchecked

[Files]
Source: "{#SourceDir}\modeldock.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\modeldock-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\modeldock.ico"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\ModelDock"; Filename: "{app}\{#AppExeName}"; IconFilename: "{app}\modeldock.ico"; WorkingDir: "{app}"
Name: "{autodesktop}\ModelDock"; Filename: "{app}\{#AppExeName}"; IconFilename: "{app}\modeldock.ico"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#AppExeName}"; Description: "启动 ModelDock"; Flags: nowait postinstall skipifsilent
