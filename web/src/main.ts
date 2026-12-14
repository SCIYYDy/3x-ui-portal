import { createApp } from 'vue'
import App from './App.vue'
import router from './router'
import { initUIState } from './stores/ui'
import './styles/main.css'

initUIState()

createApp(App).use(router).mount('#app')
