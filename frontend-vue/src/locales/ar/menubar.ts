// نصوص شريط القوائم المرسوم داخل التطبيق.
// نطاق مستقل حتى لا يتعارض مع ملفات market / welcome / settings التي يعمل عليها غيري.
export default {
  label: 'قائمة التطبيق',
  app_name: 'Chiron',
  file: {
    label: 'ملف',
    new_session: 'محادثة جديدة',
    open_settings: 'فتح الإعدادات',
    check_update: 'التحقق من التحديثات',
    about: 'حول Chiron',
    close_window: 'إغلاق النافذة',
  },
  edit: {
    label: 'تحرير',
    undo: 'تراجع',
    redo: 'إعادة',
    cut: 'قص',
    copy: 'نسخ',
    paste: 'لصق',
    select_all: 'تحديد الكل',
  },
  view: {
    label: 'عرض',
    toggle_theme: 'تبديل الوضع الداكن / الفاتح',
    toggle_fullscreen: 'تبديل ملء الشاشة',
    reload: 'إعادة تحميل الواجهة',
  },
  help: {
    label: 'مساعدة',
    about: 'حول Chiron',
    shortcuts: 'اختصارات لوحة المفاتيح',
    open_setup: 'فتح إعداد الاتصال',
    version: 'الإصدار {version}',
    checking: 'جارٍ التحقق من التحديثات…',
    up_to_date: 'لديك أحدث إصدار {version}',
    update_available: 'يتوفر الإصدار {version}',
    check_failed: 'تعذر التحقق من التحديثات: {reason}',
    update_unsupported: 'التحديث عبر الإنترنت غير متاح في هذه البيئة',
  },
  about: {
    title: 'حول Chiron',
    version: 'الإصدار',
    platform: 'المنصة',
    runtime: 'بيئة التشغيل',
    close: 'إغلاق',
  },
  action_failed: 'فشل الإجراء: {reason}',
}
