import { defineConfig, mergeConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { tokenrouterPlugin } from '@tokenflux/tokenrouter-plugin-sdk/vite'

export default defineConfig(mergeConfig(
 tokenrouterPlugin({ pluginId: 'tokenflux.welfare', outDir: '../dist/frontend' }),
 {
  plugins: [vue()],
  server: { proxy: { '/__welfare_api': { target: 'http://127.0.0.1:18189', rewrite: path => path.replace(/^\/__welfare_api/, '') } } },
 },
))
