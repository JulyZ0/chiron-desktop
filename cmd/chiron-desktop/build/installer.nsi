; Chiron Desktop 安装程序（NSIS 3）
;
; 由 `scripts/package-windows.ps1` 调用：脚本先装配 staging 目录，
; 再执行 `makensis /DSTAGE=<staging> /DOUTFILE=<输出> installer.nsi`。
;
; 与旧版（tmp/ 里的临时脚本）的差别：载荷目录与输出路径都由构建脚本
; 通过 /D 传入，本文件不含任何机器相关路径。

unicode true
!include "MUI2.nsh"
!include "x64.nsh"

!ifndef STAGE
  !error "必须通过 /DSTAGE=<staging 目录> 指定载荷目录"
!endif
!ifndef OUTFILE
  !define OUTFILE "Chiron-Desktop-Setup.exe"
!endif
!ifndef APPVERSION
  !define APPVERSION "0.0.0-dev"
!endif

!define APPNAME "Chiron Desktop"
!define EXENAME "chiron-desktop.exe"
!define PUBLISHER "JulyZ0"
!define REGROOT "Software\${PUBLISHER}\ChironDesktop"
!define UNREGROOT "Software\Microsoft\Windows\CurrentVersion\Uninstall\ChironDesktop"

Name "${APPNAME}"
BrandingText "${APPNAME}"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\Chiron"
InstallDirRegKey HKCU "${REGROOT}" "InstallDir"
RequestExecutionLevel user
SetCompressor /SOLID lzma
SetCompressorDictSize 128
ShowInstDetails show
ShowUninstDetails show

!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXENAME}"
!define MUI_FINISHPAGE_RUN_TEXT "立即启动 Chiron Desktop"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

Section "Chiron Desktop" SEC_MAIN
  SectionIn RO
  SetOutPath "$INSTDIR"
  File /r "${STAGE}\*.*"

  WriteUninstaller "$INSTDIR\Uninstall.exe"

  CreateDirectory "$SMPROGRAMS\${APPNAME}"
  CreateShortcut "$SMPROGRAMS\${APPNAME}\${APPNAME}.lnk" "$INSTDIR\${EXENAME}"
  CreateShortcut "$SMPROGRAMS\${APPNAME}\卸载 ${APPNAME}.lnk" "$INSTDIR\Uninstall.exe"
  CreateShortcut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXENAME}"

  WriteRegStr HKCU "${REGROOT}" "InstallDir" "$INSTDIR"
  WriteRegStr HKCU "${REGROOT}" "Version" "${APPVERSION}"

  WriteRegStr HKCU "${UNREGROOT}" "DisplayName" "${APPNAME}"
  WriteRegStr HKCU "${UNREGROOT}" "DisplayVersion" "${APPVERSION}"
  WriteRegStr HKCU "${UNREGROOT}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKCU "${UNREGROOT}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNREGROOT}" "DisplayIcon" "$INSTDIR\${EXENAME}"
  WriteRegStr HKCU "${UNREGROOT}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNREGROOT}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNREGROOT}" "NoModify" 1
  WriteRegDWORD HKCU "${UNREGROOT}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  Delete "$DESKTOP\${APPNAME}.lnk"
  Delete "$SMPROGRAMS\${APPNAME}\${APPNAME}.lnk"
  Delete "$SMPROGRAMS\${APPNAME}\卸载 ${APPNAME}.lnk"
  RMDir "$SMPROGRAMS\${APPNAME}"

  DeleteRegKey HKCU "${UNREGROOT}"
  DeleteRegKey HKCU "${REGROOT}"

  ; 用户数据在 %APPDATA%\Chiron，卸载不删。
  RMDir /r "$INSTDIR"
SectionEnd
