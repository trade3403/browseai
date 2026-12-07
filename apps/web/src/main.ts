import {createApp} from 'vue'
import App from './App.vue'
import './style.css'
// Keep the existing mock workspace separate from the authenticated viewer.
if (window.location.pathname === '/browser/view') {
  void import('./components/RemoteBrowserWorkspace.vue').then(({default: View}) => createApp(View).mount('#app'))
} else {
  createApp(App).mount('#app')
}
