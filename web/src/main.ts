import '@fontsource-variable/source-serif-4/index.css'
import '@fontsource-variable/dm-sans/index.css'
import '@fontsource-variable/literata/index.css'
import { mount } from 'svelte'
import './lib/posthog'
import App from './App.svelte'
import './style.css'

mount(App, { target: document.getElementById('app')! })
