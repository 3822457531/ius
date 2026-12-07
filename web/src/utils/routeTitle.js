// 路由/菜单标题的唯一解析规则。
//
// 背景：中文文案过去直接写在 router meta 和侧边栏 items 里，切语言时这两处壳层永远是中文。
// 契约：数据只存 `titleKey`（i18n key），翻译在渲染时做；`title` 仅作为未迁移条目的兜底。
// 因此迁移一条路由/菜单只需补 titleKey，不碰任何消费点。
//
// t 由调用方注入（i18n.global.t 或组件内 t），本模块不认识 vue-i18n。
export function routeTitle(t, meta) {
  if (meta?.titleKey) return t(meta.titleKey)
  return meta?.title || ''
}

// 语言切换时必须重新求值，所以消费方要用 computed/模板表达式，不能把结果存进 store 后冻结。
export const routeTitleKey = (meta) => meta?.titleKey || ''