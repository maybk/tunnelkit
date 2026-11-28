import { createApp } from 'vue'
import { createPinia } from 'pinia'
import './styles/index.css'
import App from './App.vue'
import { router } from './router'

const app = createApp(App).use(createPinia()).use(router)

void router.isReady().then(() => {
  app.mount('#app')
})
