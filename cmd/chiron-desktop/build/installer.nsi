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
!include "LogicLib.nsh"

!ifndef STAGE
  !error "必须通过 /DSTAGE=<staging 目录> 指定载荷目录"
!endif
!ifndef OUTFILE
  !define OUTFILE "Chiron-Desktop-Setup.exe"
!endif
!ifndef APPVERSION
  !define APPVERSION "0.0.0-dev"
!endif
; 安装程序/卸载程序的图标（编译期嵌入安装包本身，不随载荷分发）。
;
; 由 package-windows.ps1 传 /DAPPICON=<仓库根的绝对路径>：包脚本本来就用
; Push-Location 切到本文件所在目录再调 makensis，所以这里刻意不给"看起来能跑"
; 的相对路径兜底 —— 默认值按「本文件在 cmd/chiron-desktop/build/」算，往上三级
; 才是仓库根，只在有人手工在本目录里调 makensis 时成立。
!ifndef APPICON
  !define APPICON "..\..\..\assets\appicon\appicon.ico"
!endif
!if /FileExists "${APPICON}"
!else
  !error "找不到安装程序图标：${APPICON}（用 /DAPPICON=<appicon.ico 绝对路径> 指定）"
!endif

!define APPNAME "Chiron Desktop"
!define EXENAME "chiron-desktop.exe"
!define PUBLISHER "JulyZ0"
!define REGROOT "Software\${PUBLISHER}\ChironDesktop"
!define UNREGROOT "Software\Microsoft\Windows\CurrentVersion\Uninstall\ChironDesktop"

; 卸载时是否保留用户资料（0=删除，1=保留）。静默卸载默认保留。
Var KeepUserData

Name "${APPNAME}"
BrandingText "${APPNAME}"
OutFile "${OUTFILE}"
; 安装包 exe 自身的图标 + 卸载程序 exe 的图标，以及 MUI 向导页上的大图标。
; 注意：这两个指令只影响安装/卸载程序；被安装的 chiron-desktop.exe 的文件图标
; 来自构建期链接进壳的 .syso（见 Taskfile.yml 的 generate:syso）。
Icon "${APPICON}"
UninstallIcon "${APPICON}"
!define MUI_ICON "${APPICON}"
!define MUI_UNICON "${APPICON}"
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

; 卸载前询问是否保留用户资料。
;
; 静默卸载（/S）不能弹窗，默认保留——删除数据必须是显式选择。
; 用户数据在 %APPDATA%\Chiron（数据库、会话、配置、日志）。
Function un.onInit
  IfSilent keep_data
  StrCpy $0 "是否保留用户资料？$\r$\n$\r$\n是：保留数据库、会话、配置与日志，重新安装后可继续使用（推荐）。$\r$\n否：永久删除这些数据。$\r$\n$\r$\n请先退出 Chiron 再继续卸载。"
  MessageBox MB_YESNO|MB_ICONQUESTION "$0" IDYES keep_data
  StrCpy $KeepUserData "0"
  Goto done
  keep_data:
    StrCpy $KeepUserData "1"
  done:
FunctionEnd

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

  ${If} $KeepUserData != "1"
    ; 用户选择删除资料：数据库、会话、配置与日志都在这里。
    RMDir /r "$APPDATA\Chiron"
  ${EndIf}

  RMDir /r "$INSTDIR"
SectionEnd
