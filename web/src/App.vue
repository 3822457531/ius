<template>
  <el-config-provider :locale="elementPlusLocale">
    <router-view/>
    <MemberTierBadge />
  </el-config-provider>
</template>

<script setup>
import { computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import {ElConfigProvider} from 'element-plus';
import { Locale } from 'vant'
import { useI18n } from 'vue-i18n'
import MemberTierBadge from './components/MemberTierBadge.vue'
import { routeTitle } from '@/utils/routeTitle'
import elZhCn from 'element-plus/es/locale/lang/zh-cn'
import elEn from 'element-plus/es/locale/lang/en'
import elJa from 'element-plus/es/locale/lang/ja'
import elKo from 'element-plus/es/locale/lang/ko'
import vantZhCn from 'vant/es/locale/lang/zh-CN'
import vantEn from 'vant/es/locale/lang/en-US'
import vantJa from 'vant/es/locale/lang/ja-JP'
import vantKo from 'vant/es/locale/lang/ko-KR'

const { t, locale } = useI18n()
const route = useRoute()

// 切语言后浏览器标题要立刻跟着换：停在同一页时路由守卫不会再跑，
// 只靠 beforeEach 会让标签栏一直是上一门语言。
watch([locale, () => route.meta], () => {
  const title = routeTitle(t, route.meta)
  if (title) document.title = `${title} | ${process.env.VUE_APP_TITLE}`
})

const elementPlusLocaleMap = {
  'zh-CN': elZhCn,
  'en-US': elEn,
  ja: elJa,
  'ja-JP': elJa,
  'kr-KR': elKo,
}

const elementPlusLocale = computed(() => elementPlusLocaleMap[locale.value] || elEn)

// Vant 自带文案（dialog 的确定/取消、uploader、search 等）默认锁死 zh-CN，
// 只翻 vue-i18n 会出现「页面英文、按钮中文」。这里把组件库语言跟 i18n.locale 绑在一起。
// 注意 Vant 的 key 与项目不完全一致：ja → ja-JP、kr-KR → ko-KR。
const vantLocaleMap = {
  'zh-CN': ['zh-CN', vantZhCn],
  'en-US': ['en-US', vantEn],
  ja: ['ja-JP', vantJa],
  'ja-JP': ['ja-JP', vantJa],
  'kr-KR': ['ko-KR', vantKo],
}
watch(locale, (next) => {
  const [lang, messages] = vantLocaleMap[next] || vantLocaleMap['en-US']
  Locale.use(lang, messages)
}, { immediate: true })

const debounce = (fn, delay) => {
  let timer
  return (...args) => {
    if (timer) {
      clearTimeout(timer)
    }
    timer = setTimeout(() => {
      fn(...args)
    }, delay)
  }
}

const _ResizeObserver = window.ResizeObserver;
window.ResizeObserver = class ResizeObserver extends _ResizeObserver {
  constructor(callback) {
    callback = debounce(callback, 200);
    super(callback);
  }
}
</script>

<style lang="stylus">
html, body {
  height: 100%;
  margin: 0;
  padding: 0;
}

#app {
  margin: 0 !important;
  padding: 0 !important;
  font-family: Helvetica Neue, Helvetica, PingFang SC, Hiragino Sans GB, Microsoft YaHei, Arial, sans-serif
  -webkit-font-smoothing: antialiased;
  text-rendering: optimizeLegibility;
}

.el-overlay-dialog {
  display flex
  justify-content center
  align-items center
  overflow hidden

  .el-dialog {
    margin 0;

    .el-dialog__body {
      max-height 90vh
    }
  }
}

.ellipsis {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
