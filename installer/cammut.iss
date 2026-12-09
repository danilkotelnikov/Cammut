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
begin
  ModePage := CreateInputOptionPage(wpSelectDir,
    'Hosting Mode', 'Choose how you want to host Cammut',
    'Select Localhost for a single workstation or local VM, or Custom Domain to host Cammut behind HTTPS on a public VM.',
    True, False);
  ModePage.Add('Localhost (http://127.0.0.1:7421 and http://cammut.localhost:7422/console/)');
  ModePage.Add('Custom Domain on this VM (https://your-domain.example)');
  ModePage.Values[0] := True;

  DomainPage := CreateInputQueryPage(ModePage.ID,
    'Custom Domain Configuration', 'Provide your domain and optional initial admin account',
    'Enter the DNS domain pointing to this VM (leave Domain blank in Localhost mode).');
  DomainPage.Add('Custom Domain (e.g. cammut.example.org):', False);
  DomainPage.Add('Initial Admin Username (optional, e.g. admin):', False);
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
  ModeStr, DomStr, AdminStr, DataDir: String;
begin
  DataDir := ExpandConstant('{localappdata}\Cammut');
  if ModePage.Values[1] then
    ModeStr := 'domain'
  else
    ModeStr := 'localhost';
  Result := 'setup -mode ' + ModeStr + ' -dir "' + DataDir + '" -bin-dir "' + ExpandConstant('{app}') + '" -token-label default-agent -non-interactive';
  DomStr := Trim(DomainPage.Values[0]);
  if (ModeStr = 'domain') and (DomStr <> '') then
    Result := Result + ' -domain "' + DomStr + '"';
  AdminStr := Trim(DomainPage.Values[1]);
  if AdminStr <> '' then
    Result := Result + ' -admin-user "' + AdminStr + '"';
end;
