/**
 * Точка входа веб-клиента Transit Lab: шрифт Wix Madefor Display из
 * пакета (без внешних CDN), стили, корневой компонент и регистрация service
 * worker в собранной версии.
 */
import '@fontsource/wix-madefor-display/400.css';
import '@fontsource/wix-madefor-display/500.css';
import '@fontsource/wix-madefor-display/600.css';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './app/App';
import './styles/app.css';

const root = document.getElementById('root');
if (root) {
  createRoot(root).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}

if (import.meta.env.PROD && 'serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('./sw.js').catch((err: unknown) => {
      console.warn('service worker registration failed', err);
    });
  });
}
