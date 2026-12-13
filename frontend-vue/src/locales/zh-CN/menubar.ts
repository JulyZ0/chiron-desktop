// 自绘菜单栏（Application Menu Bar）的文案域。
//
// 单独开一个域而不是塞进 common：三个人同时在改 market / welcome / settings，
// 挤进已有文件必然冲突；这里保持整份文件只被菜单栏组件引用。
export default {
  label: '应用菜单',
  app_name: 'Chiron',
  file: {
    label: '文件',
    new_session: '新建会话',
    open_settings: '打开设置',
    check_update: '检查更新',
    about: '关于 Chiron',
    close_window: '关闭窗口',
  },
  edit: {
    label: '编辑',
    undo: '撤销',
    redo: '重做',
    cut: '剪切',
    copy: '复制',
    paste: '粘贴',
    select_all: '全选',
  },
  view: {
    label: '视图',
    toggle_theme: '切换深色 / 浅色',
    toggle_fullscreen: '切换全屏',
    reload: '重新加载界面',
  },
  help: {
    label: '帮助',
    about: '关于 Chiron',
    shortcuts: '键盘快捷键',
    open_setup: '打开连接设置',
    version: '版本 {version}',
    checking: '正在检查更新…',
    up_to_date: '已是最新版本 {version}',
    update_available: '发现新版本 {version}',
    check_failed: '检查更新失败：{reason}',
    update_unsupported: '当前环境不支持在线更新',
  },
  about: {
    title: '关于 Chiron',
    version: '版本',
    platform: '平台',
    runtime: '运行时',
    close: '关闭',
  },
  action_failed: '操作失败：{reason}',
}
