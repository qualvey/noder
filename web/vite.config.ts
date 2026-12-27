import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath, URL } from 'node:url'

const APIPort = 8081

// 构建产物输出到后端 static/（后端挂载 /static 与 "/" 兜底）
export default defineConfig({
  plugins: [
    vue(),
    tailwindcss(),
  ],
  "resolve": {
    "alias": {
      '@': fileURLToPath(new URL('./src', import.meta.url)),

    }
  },
  // 绝对路径 base：生产为根路径反代部署。相对 base ('./') 在二级路由
  // (/agents/:id、/tools/*) 下会把 assets/api 解析到错误路径导致白屏，
  // 故不再使用；若日后需要子路径部署，改服务端注入 base，另开工单。
  base: '/',
  build: {
    outDir: '../static',
    emptyOutDir: true,
  },
  server: {
    port: 5273,
    proxy: {
      '/api': {
        target: `http://127.0.0.1:${APIPort}`,
        changeOrigin: true,
      },
      '/sub': {
        target: `http://127.0.0.1:${APIPort}`,
        changeOrigin: true,
      },
      '/node/': {
        target: `http://127.0.0.1:${APIPort}`,
        changeOrigin: true,
      },
      '/dl': {
        target: `http://127.0.0.1:${APIPort}`,
        changeOrigin: true,
      },
    },
  },
})
