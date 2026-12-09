import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileViewerRenderers } from '@file-viewer/vite-plugin'
import Components from 'unplugin-vue-components/vite'
import { AntDesignVueResolver } from 'unplugin-vue-components/resolvers'
import { compression, defineAlgorithm } from 'vite-plugin-compression2'
import AutoImport from 'unplugin-auto-import/vite'
import { visualizer } from 'rollup-plugin-visualizer'
import path from 'path'
import { fileURLToPath } from 'url'
import { constants as zlibConstants } from 'zlib'

const __dirname = import.meta.dirname ?? path.dirname(fileURLToPath(import.meta.url))

const COMPRESSIBLE_ASSETS = /\.(?:js|mjs|cjs|css|html|svg|json|map|txt|xml)$/

const API_ORIGIN = process.env.CHIRON_DEV_API_ORIGIN || 'http://localhost:8080'
const WS_ORIGIN = API_ORIGIN.replace(/^http/, 'ws')

export default defineConfig(({ mode }) => ({
  base: mode === 'desktop' ? './' : '/',
  plugins: [
    vue(),
    fileViewerRenderers({
      copyAssets: true,
      inject: false,
    }),
    AutoImport({
      imports: ['vue', 'vue-router'],
      dts: 'src/auto-imports.d.ts',
    }),
    Components({
      resolvers: [AntDesignVueResolver({ importStyle: false })],
      dts: 'src/components.d.ts',
    }),
    compression({
      algorithms: [defineAlgorithm('gzip', { level: 6 })],
      include: COMPRESSIBLE_ASSETS,
      threshold: 1024,
      deleteOriginalAssets: false,
    }),
    compression({
      algorithms: [defineAlgorithm('brotliCompress', {
        params: { [zlibConstants.BROTLI_PARAM_QUALITY]: 9 },
      })],
      include: COMPRESSIBLE_ASSETS,
      threshold: 1024,
      deleteOriginalAssets: false,
    }),
    ...(process.env.ANALYZE ? [visualizer({
      open: true,
      gzipSize: true,
      brotliSize: true,
      filename: 'dist/stats.html',
    }) as any] : []),
  ],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, 'src'),
    },
    dedupe: ['vue'],
  },
  server: {
    proxy: {
      '/v1': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
      '/events': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
      '/ws': {
        target: WS_ORIGIN,
        ws: true,
      },
      '/metrics': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
      '/submit': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
      '/cancel': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
      '/media': {
        target: API_ORIGIN,
        changeOrigin: true,
      },
    },
  },
  build: {
    target: 'es2020',
    minify: 'esbuild',
    sourcemap: false,
    cssCodeSplit: true,
    chunkSizeWarningLimit: 1000,
    rollupOptions: {
      output: {
        hoistTransitiveImports: false,
      },
      treeshake: {
        moduleSideEffects: 'no-external',
      },
    },
  },
}))
