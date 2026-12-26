Unicode true
ManifestDPIAware true

!ifndef INFO_PRODUCTNAME
  !define INFO_PRODUCTNAME "EmberMesh"
!endif
!ifndef INFO_PROJECTNAME
  !define INFO_PROJECTNAME "embermesh"
!endif
!ifndef INFO_COMPANYNAME
  !define INFO_COMPANYNAME "EmberMesh"
!endif
!ifndef INFO_PRODUCTVERSION
  !define INFO_PRODUCTVERSION "0.2.0"
!endif
!ifndef INFO_COPYRIGHT
  !define INFO_COPYRIGHT "Copyright (c) 2026 EmberMesh Contributors"
!endif
!ifndef NODE_BINARY_PATH
  !define NODE_BINARY_PATH "..\..\..\bin\embermesh-node.exe"
!endif
!ifndef STUDIO_BINARY_PATH
  !define STUDIO_BINARY_PATH "..\..\..\bin\embermesh-studio.exe"
!endif

VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"
VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} & Studio Offline Installer (Zero WebView Runtime)"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

RequestExecutionLevel user

!include "MUI2.nsh"
!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\bin\${INFO_PROJECTNAME}-windows-installer.exe"
InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
ShowInstDetails show

Section "Install"
    SetOutPath "$INSTDIR"
    File "/oname=embermesh-node.exe" "${NODE_BINARY_PATH}"
    ; Retain embermesh.exe compatibility entry for existing v0.1 autostart shortcuts/registry entries.
    File "/oname=embermesh.exe" "${NODE_BINARY_PATH}"
    File "/oname=embermesh-studio.exe" "${STUDIO_BINARY_PATH}"

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\embermesh-node.exe"
    CreateShortcut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\embermesh-node.exe"
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME} Studio.lnk" "$INSTDIR\embermesh-studio.exe"
    CreateShortcut "$DESKTOP\${INFO_PRODUCTNAME} Studio.lnk" "$INSTDIR\embermesh-studio.exe"

    WriteUninstaller "$INSTDIR\uninstall.exe"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayName" "${INFO_PRODUCTNAME}"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "UninstallString" '"$INSTDIR\uninstall.exe"'
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayIcon" "$INSTDIR\embermesh-studio.exe"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "DisplayVersion" "${INFO_PRODUCTVERSION}"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}" "Publisher" "${INFO_COMPANYNAME}"
SectionEnd

Section "Uninstall"
    Delete "$INSTDIR\embermesh-node.exe"
    Delete "$INSTDIR\embermesh.exe"
    Delete "$INSTDIR\embermesh-studio.exe"
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"
    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME} Studio.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME} Studio.lnk"
    DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\${INFO_PRODUCTNAME}"
SectionEnd
