<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const REPOS = [
  { key: 'main', url: 'https://github.com/JulyZ0/chiron-desktop' },
] as const
</script>

<template>
  <div class="about-panel">
    <div class="about-block">
      <div class="about-title">
        {{ $t('settings.about_title') }}
      </div>
      <p class="about-desc">
        {{ $t('settings.about_desc') }}
      </p>
    </div>

    <div class="about-block">
      <div class="about-title">
        {{ $t('settings.about_repos') }}
      </div>
      <p class="about-desc">
        {{ $t('settings.about_repos_hint') }}
      </p>
      <ul class="about-links">
        <li v-for="repo in REPOS" :key="repo.key">
          <span class="about-link-label">{{ $t(`settings.about_repo_${repo.key}`) }}</span>
          <a
            :href="repo.url"
            target="_blank"
            rel="noopener noreferrer"
            class="about-link"
          >{{ repo.url }}</a>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.about-block { padding-block: 4px 20px; }
.about-block + .about-block { border-top: var(--hairline-width) solid var(--border-card, var(--border)); padding-top: 20px; }
.about-title { font-weight: var(--fw-semibold); color: var(--text-primary); margin-bottom: 12px; }
.about-desc { margin: 0 0 12px; color: var(--text-secondary); font-size: var(--fs-sm); line-height: 1.7; }
.about-links { margin: 0; padding-inline-start: 20px; color: var(--text-secondary); font-size: var(--fs-sm); }
.about-links li { margin-bottom: 8px; }
.about-link-label { margin-inline-end: 8px; color: var(--text-primary); }
.about-link {
  color: var(--color-primary, #1677ff);
  overflow-wrap: anywhere;
  text-decoration: none;
}
.about-link:hover { text-decoration: underline; }
</style>
