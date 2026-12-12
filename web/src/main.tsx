import {StrictMode, forwardRef, type AnchorHTMLAttributes} from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter, Link as RouterLink} from 'react-router-dom';
import '@astryxdesign/core/reset.css';
import '@astryxdesign/core/astryx.css';
import '@fontsource-variable/inter';
import {Theme} from '@astryxdesign/core/theme';
import {LinkProvider} from '@astryxdesign/core/Link';
import {ToastViewport} from '@astryxdesign/core/Toast';
import {themes, defaultThemeSlug, themeModes} from './astryx-themes';
import {App} from './App';

// Route Astryx links (SideNav items, Link, Button href) through the client-side router.
// React Router renders absolute URLs as ordinary external links.
const AppLink = forwardRef<HTMLAnchorElement, AnchorHTMLAttributes<HTMLAnchorElement> & {href: string}>(
  function AppLink({href, ...rest}, ref) {
    return <RouterLink ref={ref} to={href} {...rest} />;
  },
);

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <Theme theme={themes[defaultThemeSlug]} mode={themeModes[defaultThemeSlug] ?? 'system'}>
      <BrowserRouter>
        <LinkProvider component={AppLink}>
          <ToastViewport position="bottomEnd">
            <App />
          </ToastViewport>
        </LinkProvider>
      </BrowserRouter>
    </Theme>
  </StrictMode>,
);
