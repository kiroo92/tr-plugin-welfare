import { definePlugin } from '@tokenflux/tokenrouter-plugin-sdk'
import HomePage from './pages/HomePage.vue'
import './style.css'

function register(): void {
 definePlugin({ pages: { home: HomePage, admin: () => import('./pages/AdminPage.vue').then(module => module.default) } })
}

if (import.meta.env.DEV) void import('./dev').then(register)
else register()
