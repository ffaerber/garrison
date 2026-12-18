import { mount } from 'svelte';
// The look's fonts, served with the app (app.css).
import '@fontsource/chakra-petch/600.css';
import '@fontsource/chakra-petch/700.css';
import '@fontsource/inter/400.css';
import '@fontsource/inter/500.css';
import '@fontsource/inter/600.css';
import '@fontsource/jetbrains-mono/400.css';
import '@fontsource/jetbrains-mono/600.css';
import './app.css';
import App from './App.svelte';

mount(App, { target: document.getElementById('app') });
