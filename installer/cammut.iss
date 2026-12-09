; Cammut Graphical & Silent Installer (Inno Setup 7).
; Allows selecting Localhost (http://127.0.0.1:7421) or Custom Domain (https://<domain>)
; during installation and configures the exact same generalized, obfuscated binaries.

[Setup]
AppId={{4E9D2A81-5B2F-43A8-9D1C-8A04C3B6F210}
AppName=Cammut
AppVersion={#AppVersion}
AppPublisher=Cammut
DefaultDirName={localappdata}\Programs\Cammut
DefaultGroupName=Cammut
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
OutputDir={#OutDir}
OutputBaseFilename=Cammut-Setup-{#AppVersion}-win-x64
Compression=lzma2/max
SolidCompression=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
CloseApplications=yes
WizardStyle=modern

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; Flags: unchecked

[Files]
Source: "{#Stage}\*"; DestDir: "{app}"; Flags: recursesubdirs createallsubdirs ignoreversion

[Icons]
Name: "{autoprograms}\Cammut"; Filename: "{localappdata}\Cammut\start-cammut.cmd"; WorkingDir: "{localappdata}\Cammut"
Name: "{autodesktop}\Cammut"; Filename: "{localappdata}\Cammut\start-cammut.cmd"; WorkingDir: "{localappdata}\Cammut"; Tasks: desktopicon

[Run]
Filename: "{app}\cammut.exe"; Parameters: "{code:GetSetupParams}"; StatusMsg: "Initializing Cammut vault, database, and hosting configuration..."; Flags: runhidden waituntilterminated

[Code]
var
  ModePage: TInputOptionWizardPage;
  DomainPage: TInputQueryWizardPage;

procedure InitializeWizard;
var
  ParamMode: String;
begin
  ModePage := CreateInputOptionPage(wpSelectDir,
    'Hosting Mode', 'Choose how you want to host Cammut',
    'Select Localhost for a single workstation or local VM, or Custom Domain to host Cammut behind HTTPS on a public VM.',
    True, False);
  ModePage.Add('Localhost (http://127.0.0.1:7421 and http://cammut.localhost:7422/console/)');
  ModePage.Add('Custom Domain on this VM (https://your-domain.example)');
  ParamMode := Lowercase(Trim(ExpandConstant('{param:MODE|}')));
  if ParamMode = 'domain' then
    ModePage.Values[1] := True
  else
    ModePage.Values[0] := True;

  DomainPage := CreateInputQueryPage(ModePage.ID,
    'Hosting & Admin Configuration', 'Provide your domain (when using Custom Domain mode) and optional initial admin account',
    'One-time bootstrap credentials will be saved to %LOCALAPPDATA%\Cammut\initial-credentials.txt.');
  DomainPage.Add('Custom Domain (required only in Custom Domain mode, e.g. cammut.example.org):', False);
  DomainPage.Add('TLS Email for Let''s Encrypt ACME notices (optional, e.g. ops@example.org):', False);
  DomainPage.Add('Initial Admin Username (optional, e.g. admin):', False);
  DomainPage.Values[0] := Trim(ExpandConstant('{param:DOMAIN|}'));
  DomainPage.Values[1] := Trim(ExpandConstant('{param:TLSEMAIL|}'));
  DomainPage.Values[2] := Trim(ExpandConstant('{param:ADMINUSER|}'));
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := False;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if (CurPageID = DomainPage.ID) and ModePage.Values[1] then
  begin
    if Trim(DomainPage.Values[0]) = '' then
    begin
      MsgBox('Please enter a valid domain name (for example cammut.example.org) or go back and choose Localhost.', mbError, MB_OK);
      Result := False;
    end;
  end;
end;

function GetSetupParams(Param: String): String;
var
  ModeStr, DomStr, EmailStr, AdminStr, DataDir: String;
begin
  DataDir := ExpandConstant('{localappdata}\Cammut');
  if ModePage.Values[1] then
    ModeStr := 'domain'
  else
    ModeStr := 'localhost';
  Result := 'setup -mode ' + ModeStr + ' -dir "' + DataDir + '" -bin-dir "' + ExpandConstant('{app}') + '" -token-label default-agent -non-interactive';
  DomStr := Trim(DomainPage.Values[0]);
  EmailStr := Trim(DomainPage.Values[1]);
  AdminStr := Trim(DomainPage.Values[2]);
  if (ModeStr = 'domain') and (DomStr <> '') then
    Result := Result + ' -domain "' + DomStr + '"';
  if (ModeStr = 'domain') and (EmailStr <> '') then
    Result := Result + ' -tls-email "' + EmailStr + '"';
  if AdminStr <> '' then
    Result := Result + ' -admin-user "' + AdminStr + '"';
end;
