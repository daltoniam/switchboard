import { createRequire } from 'node:module';
import { readFileSync, readdirSync } from 'node:fs';

const cliRequire = createRequire(process.argv[1]);
const { default: presetIcons } = cliRequire('@unocss/preset-icons');
const { default: presetWind3 } = cliRequire('@unocss/preset-wind3');
const lucide = cliRequire('@iconify-json/lucide/icons.json');
const simpleIcons = cliRequire('@iconify-json/simple-icons/icons.json');
const themeFile = new URL('./templates/layouts/themes.json', import.meta.url);
const integrationDirectory = new URL('../integrations/', import.meta.url);
const svglBase = 'https://cdn.jsdelivr.net/gh/pheralb/svgl@f9b726cee1d1f3c697a18c880185e89d9a55bb70/static/library/';
const homarrIcons = 'https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons@519c5834ec021db50db5a0db16a510f5679ae887/svg/';
const awsLogo = { light: 'aws_light', dark: 'aws_dark' };
const githubLogo = { light: 'github_light', dark: 'github_dark' };
const ollamaLogo = { light: 'ollama_light', dark: 'ollama_dark' };
const vercelLogo = { light: 'vercel', dark: 'vercel_dark' };
const xLogo = { light: 'x', dark: 'x_dark' };
const brandedLogos = {
  aws: awsLogo,
  cloudflare: 'cloudflare', datadog: 'datadog', digitalocean: 'digitalocean',
  figma: 'figma', fly: 'fly', front: 'front',
  gcal: 'google-calendar', gchat: 'google-chat', gcp: 'google-cloud', gdrive: 'drive',
  github: githubLogo,
  gmail: 'gmail', gmeet: 'google-meet', google: 'google',
  gsheets: 'google-sheets', gslides: 'google-slides', kubernetes: 'kubernetes',
  linear: 'linear', microsoft365: 'microsoft-office', notion: 'notion',
  ollama: ollamaLogo,
  postgres: 'postgresql', posthog: 'posthog', salesforce: 'salesforce', sentry: 'sentry',
  slack: 'slack', stripe: 'stripe', suno: 'suno',
  vercel: vercelLogo,
  x: xLogo,
};
// Full-color marks from pinned repositories when SVGL has none. Recoll and
// Snipe-IT publish their official icons only as PNG.
const pinnedBrandedLogos = {
  gatus: `${homarrIcons}gatus.svg`,
  glpi: `${homarrIcons}glpi.svg`,
  gong: 'https://cdn.jsdelivr.net/gh/callback-io/allogo@95790d39b66a2bdb09661ea779fc15361d58f07f/public/logos/gongio/icon.svg',
  gpeople: `${homarrIcons}google-contacts.svg`,
  grist: `${homarrIcons}grist.svg`,
  recoll: 'https://cdn.jsdelivr.net/gh/koniu/recoll-webui@c3151abc2b4416fb4a63b7833b8c99d17e3ace6e/static/recoll.png',
  semaphoreui: `${homarrIcons}semaphore.svg`,
  signoz: 'https://cdn.jsdelivr.net/gh/gilbarbara/logos@4a5b550414be64d5c007574cd395d910d50e8950/logos/signoz.svg',
  snipeit: 'https://cdn.jsdelivr.net/gh/grokability/snipe-it@52605692e2e3a964fe0154de15642bfdc838ade8/public/img/snipe-logo-bug.png',
  wazuh: `${homarrIcons}wazuh.svg`,
  ynab: `${homarrIcons}ynab.svg`,
};
const integrationNames = { webfetch: 'web' };
const simpleLogoAliases = {
  airflow: 'apacheairflow', gdocs: 'googledocs', gforms: 'googleforms',
  gtasks: 'googletasks', paperless: 'paperlessngx', likec4excalidraw: 'excalidraw',
  onepassword: '1password',
  argoworkflows: 'argo', druid: 'apachedruid',
};
const logoSources = {
  aikido: 'https://cdn.jsdelivr.net/gh/AikidoSec/aikido-cursor-plugin@47410c0c4de89a049caed4ef2f8c6e3b8e7f24f5/assets/aikido-logo.svg',
  growthbook: 'https://cdn.jsdelivr.net/gh/gilbarbara/logos@4a5b550414be64d5c007574cd395d910d50e8950/logos/growth-book-icon.svg',
  launchdarkly: 'https://cdn.jsdelivr.net/gh/gilbarbara/logos@4a5b550414be64d5c007574cd395d910d50e8950/logos/launchdarkly-icon.svg',
  netsuite: 'https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons@519c5834ec021db50db5a0db16a510f5679ae887/svg/netsuite.svg',
  servicenow: 'https://cdn.jsdelivr.net/gh/callback-io/allogo@95790d39b66a2bdb09661ea779fc15361d58f07f/public/logos/servicenow/icon.svg',
  ramp: 'https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons@519c5834ec021db50db5a0db16a510f5679ae887/svg/ramp.svg',
  higgsfield: `${homarrIcons}higgsfield-light.svg`,
  nexus: `${homarrIcons}nexus-dark.svg`,
};
// Built-in integrations have no brand, so they use a descriptive Lucide icon.
const lucideLogos = {
  acp: 'bot-message-square', agents: 'bot', botidentity: 'id-card',
  projectinterop: 'folder-git-2', switchboard: 'cable', webfetch: 'globe',
};

// Sourcebot publishes its "SB." mark only as PNG, so it is redrawn here as a
// monochrome outline that follows the theme color like the Simple Icons logos.
const drawnLogos = {
  // Ashby's "A" mark from the app.ashbyhq.com loading screen; no public icon set ships it.
  ashby: {
    width: 216,
    height: 203,
    body: '<path fill="currentColor" fill-rule="evenodd" d="M64.536 195.28V202.971H0V195.28C16.7192 195.28 23.4068 191.602 29.4257 175.551L92.2898 0H122.05L191.267 175.551C197.955 191.936 201.299 195.28 215.677 195.28V202.971H114.216V195.28C138.285 195.28 140.316 193.112 133.085 175.551L114.693 127.4H58.8515L42.4667 174.548C37.6818 190.498 38.7274 195.28 64.536 195.28ZM85.2678 51.1607L62.5297 117.034H110.681L85.2678 51.1607Z"/>',
  },
  // Panther's head mark traced from the official logo PNG in
  // panther-labs/panther-analysis (.img, pinned e9c67b0); that PNG is a
  // wordmark and no icon set ships the mark alone.
  panther: {
    width: 556, height: 591,
    body: '<path fill="currentColor" d="M275 0L432 45L500 5L548 25L555 75L508 168L523 295L420 375L370 575L280 590L190 575L135 375L32 295L48 168L0 75L5 25L52 5L122 45Z"/>',
  },
  sourcebot: {
    body: '<g fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M9 7.6C8.3 6.6 7.2 6 5.6 6C3.6 6 2.3 7.1 2.3 8.7c0 3.6 6.9 2.3 6.9 6.2c0 1.8-1.4 3.1-3.6 3.1c-1.7 0-3-.7-3.7-1.9"/><path d="M12.5 6v12h3.9c2 0 3.3-1.2 3.3-3s-1.3-3-3.3-3h-3.9h3.5c1.7 0 2.8-1.1 2.8-3S17.7 6 16 6z"/></g><circle cx="22.2" cy="17.4" r="1.5" fill="currentColor"/>',
  },
  // Official marks with no usable pinned SVG: the pganalyze.com header and
  // rwx.com favicon are unversioned, and the Composio CDN Mobbin mark has an
  // opaque background that would mask as a solid square.
  mobbin: {
    width: 126, height: 58,
    body: '<path fill="currentColor" transform="translate(-27 -61)" d="M103.26 118.98 A0.32 0.32 0 0 0 103.49 118.88 L116.34 105.28 A0.32 0.32 0 0 1 116.89 105.50 L116.89 118.66 A0.32 0.32 0 0 0 117.21 118.98 L152.68 118.98 A0.32 0.32 0 0 0 153.00 118.66 L153.00 84.99 A0.32 0.32 0 0 0 152.68 84.67 L133.06 84.67 A0.32 0.32 0 0 1 132.74 84.35 L132.74 61.34 A0.32 0.32 0 0 0 132.42 61.02 L101.95 61.02 A0.32 0.32 0 0 0 101.72 61.12 L88.67 74.93 A0.32 0.32 0 0 1 88.12 74.71 L88.12 61.34 A0.32 0.32 0 0 0 87.80 61.02 L52.73 61.02 A0.32 0.32 0 0 0 52.50 61.12 L27.09 88.02 A0.32 0.32 0 0 0 27.00 88.24 L27.00 118.66 A0.32 0.32 0 0 0 27.32 118.98 L56.29 118.98 A0.32 0.32 0 0 0 56.52 118.88 L70.12 104.49 A0.32 0.32 0 0 1 70.67 104.70 L70.67 118.66 A0.32 0.32 0 0 0 70.99 118.98 L103.26 118.98Z"/>',
  },
  pganalyze: {
    width: 66, height: 59,
    body: '<g fill="currentColor"><path d="M61,2.5a.17.17,0,0,1,.34,0c.15.83.6,2.93.6,2.93A3.51,3.51,0,0,0,63.5,8l2.27,1.14a.17.17,0,0,1,0,.31l-2.28,1.11a3.48,3.48,0,0,0-1.59,2.56s-.48,2.09-.64,2.92a.17.17,0,0,1-.34,0c-.15-.83-.6-2.93-.6-2.93a3.51,3.51,0,0,0-1.55-2.58L56.5,9.4a.17.17,0,0,1,0-.31L58.78,8a3.48,3.48,0,0,0,1.59-2.56s.48-2.09.64-2.92"/><path d="M46.65,52.18a16.12,16.12,0,0,1-1.19-3.88.39.39,0,0,0-.53-.25,23.21,23.21,0,0,1-6.43,1.67c-.84.09-1.69.19-2.54.27s-1.67.12-2.51.13a8.16,8.16,0,0,1-1.1-.09c-.21,0-.3-.37-.35-.55l0-.15c2.51-.3,5-.62,7.49-1.17,1.1-.25,2.21-.52,3.29-.87.54-.17,1.08-.36,1.6-.57l.79-.34.31-.15a.39.39,0,0,0,.22-.36c0-.47,0-1.45,0-1.73a.2.2,0,0,0-.25-.22c-12.3,3.54-24.06,3.21-29,2.11-1.74-.39-3.14-1.05-3.54-1.78a19.61,19.61,0,0,1-1.27-3.73c-.08-.27-.75-.79-1.06-1a.1.1,0,0,0-.18.06,12.73,12.73,0,0,0,.16,5c.13.55.29,1.1.45,1.59a.19.19,0,0,1-.17.24,24.31,24.31,0,0,0-4.1.7c.4.51.82,1,1.26,1.5a18.11,18.11,0,0,1,7.67.09C21,50.15,24.55,55,26.27,57.87a29.83,29.83,0,0,0,3,.15,28.68,28.68,0,0,0,17.38-5.84"/><path d="M7.57,29.14c-.24-2.45.51-4.36,1.93-4.49a1.47,1.47,0,0,1,.47,0A4.42,4.42,0,0,0,9.59,27c.17,1.69,1.09,3,2.06,2.89a1.32,1.32,0,0,0,.87-.52c.05,2.2-.86,4-2.17,4.11S7.8,31.59,7.57,29.14M13.29,39c.65.42,1.2,2.47,1.44,3.16a3.44,3.44,0,0,0,2.53,1.74,45.38,45.38,0,0,0,6.58.74c11,.21,17.59-1.59,21.23-2.82.33-.11.88-.3.89-.83l-.1-1.51c0-.47-.14-.9-.7-.66-.25.11-.38.43-.59.6a2.82,2.82,0,0,1-.94.45c-4.21,1.36-13.21,1.8-17.6,1.88a3.71,3.71,0,0,1-3.14-1.33c-1.25-1.33-2.5-3.56-3.42-3.69-5.47-.78-5.55-3.5-5.55-3.5s.21-4.3,0-6.12c-.37-3.87-2.21-5.75-4.12-5.57-1.6.16-3.1,2.87-3.25,5.91,0,0-1,6.59,6.71,11.55"/><path d="M22.76,26.3a.43.43,0,0,0,.07.62,8.16,8.16,0,0,0,1.26.78,5.7,5.7,0,0,1,1.73,2,9.38,9.38,0,0,0,1.32,1.83.22.22,0,0,0,.36-.24,19.75,19.75,0,0,1-.75-2.11,3.77,3.77,0,0,1,0-2.53c.22-.41.42-.82.6-1.21a.46.46,0,0,0-.27-.63c-.34-.11-.7-.25-1.06-.39s-.69-.16-1.07-1.17c-.27-.75-.45-1.22-.63-1.63a.15.15,0,0,0-.29.05,14.6,14.6,0,0,0,0,1.92c.06,1.08-.12,1.23-.45,1.66a10.79,10.79,0,0,1-.8,1"/><path d="M33.9,39.77a27.92,27.92,0,0,0,8-1,3.41,3.41,0,0,0,2.71-3,43.56,43.56,0,0,0-.17-5.07,38.17,38.17,0,0,0-1.32-6.53,27.66,27.66,0,0,0-2.85-6.44c-.28-.45-.77-1.77-5.25-.81a.43.43,0,0,0-.33.62c6.63,10.74,1.35,19.07-1.08,21.78a.3.3,0,0,0,.25.5"/><path d="M31.77,9.77a.23.23,0,0,0,.06-.46A40.35,40.35,0,0,0,23,8.05a26.2,26.2,0,0,0-6,.65c-.71.26-.87,1.57-.87,1.57s5.2,1.4,6.52,3.36a.26.26,0,0,1-.05.34L14,22.08a.08.08,0,0,0,0,.1,9.3,9.3,0,0,1,1.25,4c0,.12,0,.38,0,.38a.12.12,0,0,0,.12.1.19.19,0,0,0,.1-.05s9.45-8.47,9.45-8.47a5.38,5.38,0,0,1,1.47-.93c8.24-3.52,12.34-1.92,12.93-1.66a.08.08,0,0,0,.12,0l.25-.2s-.05-.11-.05-.11L35.94,12a.54.54,0,0,0-.16-.1c-3.91-1.74-10,.44-11,.82a.22.22,0,0,1-.23-.05l-.72-.72a.21.21,0,0,1,0-.33,14.69,14.69,0,0,1,8-1.84"/><path d="M29.27,1A28.25,28.25,0,1,0,57.51,29.27,28.28,28.28,0,0,0,29.27,1m0,57.52A29.27,29.27,0,1,1,58.54,29.27,29.3,29.3,0,0,1,29.27,58.54"/></g>',
  },
  rwx: {
    width: 387.228, height: 245,
    body: '<g fill="currentColor" transform="translate(-156.386 -227.5)"><path d="M303.427 350L219.148 472.5H156.388L240.667 350L156.386 227.5H219.148L303.427 350Z"/><path d="M543.614 420.5L543.614 472.5L387.706 472.5L351.899 420.5L543.614 420.5Z"/></g>',
  },
};

const colors = {
  canvas: 'var(--bg)',
  surface: 'var(--surface)',
  hover: 'var(--surface-hover)',
  frame: 'var(--border)',
  subtle: 'var(--border-subtle)',
  content: 'var(--text)',
  secondary: 'var(--text-secondary)',
  muted: 'var(--text-muted)',
  accent: 'var(--accent)',
  'accent-dim': 'var(--accent-dim)',
  'accent-active': 'var(--accent-active)',
  positive: 'var(--green)',
  'positive-dim': 'var(--green-dim)',
  negative: 'var(--red)',
  'negative-dim': 'var(--red-dim)',
  warning: 'var(--yellow)',
  'warning-dim': 'var(--yellow-dim)',
};
const fontFamily = { mono: 'var(--font-mono)' };
const borderRadius = { ui: 'var(--radius)' };
const theme = { colors, fontFamily, borderRadius };
const cardBase = 'bg-surface border border-solid border-subtle rounded-ui p-4';
const card = [cardBase, 'mb-3'];
const integrationLink = [cardBase, 'interactive flex items-center justify-between gap-3 no-underline text-inherit mb-3'];
const integrationCard = [cardBase, 'interactive flex flex-col justify-between gap-3 no-underline text-inherit min-h-[72px] [&[hidden]]:hidden'];
const savingsBucket = [cardBase, 'flex flex-col gap-1'];
const headerBase = 'h-[var(--header-height)] shrink-0 border-b border-b-solid border-b-subtle bg-surface';
const topbar = [headerBase, 'sticky top-0 z-30 flex items-center gap-3 px-4'];
const sidebarBrand = [headerBase, 'flex flex-col justify-center px-4 mb-2'];
const iconButton = 'appearance-none inline-flex shrink-0 items-center justify-center rounded border-none shadow-none bg-transparent text-inherit cursor-pointer transition-colors duration-150 hover:bg-accent-dim active:bg-accent-active disabled:hover:bg-transparent disabled:active:bg-transparent disabled:cursor-not-allowed focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-current focus-visible:outline-offset-2 motion-reduce:transition-none';
const flashDismiss = [iconButton, 'h-8 w-8'];
const shortcuts = {
  'interactive': 'transition-colors duration-150 ease-in-out motion-reduce:transition-none hover:bg-accent-dim hover:text-accent hover:border-accent focus-visible:bg-accent-dim focus-visible:text-accent focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-accent focus-visible:outline-offset-2 active:bg-accent-active active:text-accent active:border-accent',
  topbar,
  'icon-button': iconButton,
  'refresh-icon': 'i-lucide:refresh-cw inline-block shrink-0 text-xl motion-safe:[[aria-busy=true]_&]:animate-spin motion-safe:[[aria-busy=true]_&]:animate-delay-150',
  'section-loading': 'after:i-lucide:loader-circle after:text-2xl motion-safe:after:animate-spin',
  'appearance-controls': 'flex items-center justify-end gap-3 shrink-0',
  'search-dialog': 'mx-auto top-[12vh] w-[calc(100%-2rem)] max-w-160 max-h-[80vh] overflow-y-auto rounded-ui border border-solid border-frame bg-surface text-content p-4 shadow-lg',
  'search-results': 'mt-3 max-h-80 overflow-y-auto list-none',
  'search-result': 'interactive block rounded px-3 py-2 text-sm cursor-pointer [&[aria-selected=true]]:bg-accent-dim [&[aria-selected=true]]:text-accent',
  'theme-picker': 'whitespace-nowrap',
  'theme-swatch': 'grid grid-cols-2 gap-0.5 p-1 w-5 h-5 shrink-0 rounded bg-canvas [&>span]:rounded-full',
  'theme-options': 'absolute right-0 top-full z-20 mt-1 p-1 w-72 max-w-[calc(100vw-2rem)] bg-surface text-content border border-solid border-frame rounded-ui shadow-lg',
  'theme-option': 'interactive relative flex items-center gap-2 px-2 py-2 rounded cursor-pointer text-sm',
  'status-success': 'border border-solid border-positive bg-positive-dim text-positive',
  'status-warning': 'border border-solid border-warning bg-warning-dim text-warning',
  'status-error': 'border border-solid border-negative bg-negative-dim text-negative',
  'sidebar': 'sticky top-0 h-screen w-50 min-w-max bg-surface border-r border-r-solid border-r-subtle shrink-0 flex flex-col overflow-y-auto',
  'sidebar-brand': sidebarBrand,
  'sidebar-brand-name': 'text-base font-semibold text-content tracking-[-0.01em]',
  'nav-item': 'interactive flex items-center gap-2 py-2 px-4 text-secondary no-underline text-base border-l-2 border-l-solid border-l-transparent',
  'sidebar-version': 'mt-auto py-3 px-4 border-t border-t-solid border-t-subtle text-muted text-sm font-mono',
  'main': 'flex-1 py-8 px-10 max-w-240 min-w-0',
  'page-title': 'text-xl font-semibold mb-6 tracking-[-0.015em]',
  'section-title': 'text-sm font-semibold uppercase tracking-[0.06em] text-muted mb-2.5',
  'flash': 'py-2 px-3 rounded-ui mb-4 text-base border border-solid',
  'toast-stack': 'fixed bottom-4 right-4 z-50 flex flex-col items-end gap-3 w-max max-w-[min(24rem,calc(100vw-2rem))] pointer-events-none',
  'toast': 'flex items-center justify-between gap-3 max-w-full !mb-0 shadow-lg pointer-events-auto break-words [&>span]:min-w-0',
  'flash-success': 'status-success',
  'flash-error': 'status-error',
  'flash-dismiss': flashDismiss,
  card,
  'card-grid': 'grid gap-3 [&>.card]:mb-0',
  'card-stack': 'flex flex-col gap-3 [&>*]:mb-0',
  'card-error': '[&.stat-card]:status-error [&.metric-card]:status-error [&.efficiency-item]:status-error [&_.stat-label]:text-inherit [&_.metric-label]:text-inherit [&_.efficiency-label]:text-inherit',
  'card-header': 'flex flex-wrap items-center justify-between gap-2 mb-3',
  'card-title': 'text-base font-semibold flex items-center gap-2',
  'badge': 'inline-block text-xs border border-solid py-px px-2 rounded font-medium uppercase tracking-[0.03em]',
  'badge-green': 'status-success',
  'badge-red': 'status-error',
  'badge-yellow': 'status-warning',
  'badge-muted': 'border-frame bg-hover text-muted',
  'form-group': 'mb-2.5',
  'form-label': 'block text-sm text-secondary mb-1 capitalize',
  'form-input': 'w-full bg-canvas border border-solid border-frame rounded text-content py-2 px-3 text-base font-mono transition-colors duration-150 ease-in-out file:btn file:mr-3',
  'input-secret': 'relative flex',
  'secret-toggle': 'interactive absolute right-px top-px bottom-px w-8 flex items-center justify-center bg-transparent border-none text-muted cursor-pointer rounded-l-none rounded-r-3px',
  'toggle': 'relative w-[36px] h-[20px] cursor-pointer inline-block',
  'toggle-group': 'inline-flex shrink-0 rounded-ui border border-solid border-frame overflow-hidden',
  'toggle-group-item': 'interactive inline-flex items-center justify-center px-4 py-2 text-base font-medium font-sans leading-normal bg-surface text-content border-0 rounded-none cursor-pointer [&+&]:border-l [&+&]:border-l-solid [&+&]:border-l-frame aria-pressed:bg-accent-dim aria-pressed:text-accent focus-visible:outline-offset-[-2px] disabled:opacity-50 disabled:cursor-not-allowed disabled:pointer-events-none',
  'btn': 'interactive bg-surface text-content border border-solid border-frame rounded-ui py-2 px-4 text-base font-sans leading-normal cursor-pointer font-medium no-underline inline-flex items-center gap-1.5 disabled:opacity-50 disabled:cursor-not-allowed disabled:hover:bg-surface disabled:hover:text-content disabled:hover:border-frame',
  'btn-sm': 'py-1 px-3 text-sm',
  'metrics-grid': 'card-grid [grid-template-columns:repeat(auto-fit,_minmax(min(100%,_9rem),_1fr))]',
  'stats-grid': 'metrics-grid mb-6',
  'stat-card': cardBase,
  'stat-card-negative': 'card-error',
  'stat-value': 'text-2xl font-bold tabular-nums tracking-[-0.02em]',
  'stat-label': 'text-sm text-muted mt-1',
  'integration-link': integrationLink,
  'integration-grid': 'card-grid [grid-template-columns:repeat(auto-fill,_minmax(min(100%,_14rem),_1fr))] mb-3',
  'integration-card': integrationCard,
  'integration-card-header': 'flex flex-wrap items-center gap-2',
  'integration-card-footer': 'flex flex-wrap items-center gap-2 text-sm text-muted',
  'integration-card-tools': 'text-sm text-muted',
  'tools-rows': 'flex flex-col gap-1 mt-2',
  'tool-row': 'grid [grid-template-columns:minmax(180px,_240px)_1fr] gap-3.5 items-baseline py-1.75 px-0 border-b border-b-solid border-b-subtle',
  'tool-row-name': 'font-mono text-sm text-secondary break-all',
  'tool-row-desc': 'text-sm leading-[1.45] text-muted',
  'tool-row-desc-empty': 'italic',
  'tools-hint': 'text-sm text-muted mt-1',
  'identity-editor': 'pb-0',
  'identity-editor-header': 'items-start',
  'identity-hint': 'mx-0 mt-1 mb-0 max-w-[680px] text-sm leading-normal text-secondary',
  'identity-empty': 'py-3 px-0 border-t border-t-solid border-t-subtle text-sm text-secondary',
  'identity-list': 'border-t border-t-solid border-t-subtle',
  'identity-item': 'py-4 px-0 border-b border-b-solid border-b-subtle',
  'identity-item-new': 'mt-1 border-b-none border-b-current',
  'identity-item-heading': 'flex flex-wrap items-start justify-between gap-4 mb-3.5',
  'identity-name': 'text-base font-semibold',
  'identity-id': 'inline-block mt-0.75 font-mono text-sm text-muted',
  'identity-fields': 'grid grid-cols-2 gap-x-4 gap-y-0',
  'identity-fieldset-heading': 'col-span-full mx-0 mt-1 mb-2 pt-2 border-t border-t-solid border-t-subtle text-sm font-semibold uppercase tracking-[0.06em] text-muted',
  'identity-secret-status': 'block mt-1 font-mono text-sm text-positive',
  'identity-form-actions': 'flex justify-end mt-1',
  'identity-delete': '[&.btn]:text-negative [&.btn]:border-negative [&.btn:is(:hover,:focus-visible,:active)]:status-error [&.btn:focus-visible]:outline-negative',
  'footer': 'mt-8 pt-3 border-t border-t-solid border-t-subtle text-muted text-sm break-words',
  'metrics-section': 'mb-6',
  'metric-card': cardBase,
  'metric-value': 'text-xl font-bold tabular-nums tracking-[-0.02em]',
  'metric-label': 'text-sm text-muted mt-1',
  'metrics-row': 'grid [grid-template-columns:1fr_1fr] gap-3',
  'metrics-half': 'min-w-0',
  'table-wrap': 'overflow-x-auto',
  'metrics-table': 'w-full border-collapse text-base',
  'integration-name-cell': 'capitalize',
  'top-tools-list': 'flex flex-col gap-3',
  'top-tool-item': 'flex items-center gap-2 py-1.5 px-2.5 bg-surface border border-solid border-subtle rounded-[4px] text-base',
  'top-tool-rank': 'w-[18px] h-[18px] bg-accent-dim text-accent rounded-[3px] flex items-center justify-center text-sm font-semibold shrink-0',
  'top-tool-name': 'flex-1 font-mono text-sm overflow-hidden text-ellipsis whitespace-nowrap text-secondary',
  'top-tool-calls': 'tabular-nums font-mono text-muted text-sm',
  'efficiency-grid': 'metrics-grid',
  'efficiency-item': cardBase,
  'efficiency-value': 'text-base font-bold tabular-nums tracking-[-0.01em] block',
  'efficiency-label': 'text-sm text-muted block mt-1',
  'savings-hero': 'bg-accent-dim border border-solid border-accent-dim rounded-ui p-4 mb-6 relative overflow-hidden',
  'savings-hero-head': 'relative mb-3',
  'savings-hero-label': 'text-sm uppercase tracking-[0.08em] text-muted font-medium',
  'savings-hero-value': 'text-4xl font-bold tabular-nums tracking-[-0.03em] text-content leading-[1.1] mt-1',
  'savings-hero-unit': 'text-base font-medium text-muted ml-1.5 tracking-0',
  'savings-hero-sub': 'text-base text-secondary mt-1',
  'savings-hero-dollars': 'text-positive font-medium',
  'savings-buckets': 'relative card-grid [grid-template-columns:repeat(auto-fit,_minmax(min(100%,_10rem),_1fr))]',
  'savings-bucket': savingsBucket,
  'savings-bucket-head': 'flex justify-between items-center gap-2',
  'savings-bucket-label': 'text-sm text-secondary font-medium uppercase tracking-[0.04em]',
  'savings-bucket-pct': 'text-sm tabular-nums text-accent bg-accent-dim py-px px-[6px] rounded-[3px] font-semibold',
  'savings-bucket-value': 'text-xl font-bold tabular-nums tracking-[-0.02em] text-content',
  'savings-bucket-unit': 'text-sm font-medium text-muted ml-1',
  'savings-bucket-meta': 'text-sm text-muted tabular-nums',
  'savings-bucket-blurb': 'text-sm text-muted leading-[1.4] mt-0.5',
  'savings-hero-foot': 'relative text-sm text-muted mt-3 pt-3 border-t border-t-solid border-t-subtle',
  'slack-desc': 'text-secondary text-base leading-[1.6]',
  'slack-steps': 'mt-3 flex flex-col gap-3',
  'slack-step': 'flex gap-2.5 items-start',
  'slack-step-num': 'shrink-0 w-[24px] h-[24px] bg-accent text-white rounded-full flex items-center justify-center text-sm font-semibold',
  'slack-step-detail': 'text-secondary text-base mt-0.5',
  'slack-link': 'interactive text-accent no-underline',
  'slack-code-block': 'bg-canvas border border-solid border-subtle rounded-ui p-2.5 mt-1.5 relative',
  'slack-textarea': 'font-mono text-base resize-y min-h-[56px]',
  'slack-token-meta': 'flex gap-5 text-base text-secondary',
};

const wind3 = presetWind3();
const collections = { lucide: () => lucide };
const icons = presetIcons({ collections });
const presets = [wind3, icons];
const safelist = Object.keys(shortcuts);
const preflights = [{ getCSS: appearanceCSS }, { getCSS: integrationCSS }];

export default { theme, shortcuts, presets, safelist, preflights };

function appearanceCSS() {
  const appearance = JSON.parse(readFileSync(themeFile, 'utf8'));
  const { themes, defaults, fontSizes } = appearance;
  const byID = new Map(themes.map(option => [option.id, option]));
  const light = byID.get(defaults.light);
  const dark = byID.get(defaults.dark);
  const rules = themes.map(option => `[data-theme="${option.id}"]{${themeVariables(option)}}`);
  const sizes = fontSizes.map(size => `[data-font-size="${size}"],.font-size-option[data-size="${size}"]{font-size:${size}%}`);
  const css = [`:root{${themeVariables(light)}}`,
    `@media(prefers-color-scheme:dark){:root:not([data-theme]){${themeVariables(dark)}}}`,
    ...rules, ...sizes].join('\n');
  return css;
}

function themeVariables(option) {
  const colors = Object.entries(option.colors).map(([name, value]) => `--${name}:${value}`);
  const chevron = selectChevron(option.colors['text-muted']);
  const declarations = [`color-scheme:${option.scheme}`, ...colors, `--select-chevron:${chevron}`].join(';');
  return declarations;
}

function selectChevron(color) {
  const body = lucide.icons['chevron-down'].body.replaceAll('currentColor', color);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${lucide.width} ${lucide.height}">${body}</svg>`;
  const image = `url("data:image/svg+xml,${encodeURIComponent(svg)}")`;
  return image;
}

function integrationCSS() {
  const entries = readdirSync(integrationDirectory, { withFileTypes: true });
  const directories = entries.filter(entry => entry.isDirectory()).map(entry => entry.name);
  const names = [...directories, 'google'].toSorted();
  const rules = names.map(integrationLogo).filter(Boolean);
  const themes = integrationLogoThemes();
  const css = ['/* Integration logos: SVGL, Simple Icons, Lucide, Iconify Logos, Dashboard Icons, Allogo and pinned project repositories. Sources in web/style.js. */', ...rules, themes].join('\n');
  process.stdout.write(`Styled logos for ${rules.length}/${names.length} integration entries.\n`);
  return css;
}

function integrationLogo(directory) {
  const name = integrationNames[directory] ?? directory;
  if (!/^[a-z0-9-]+$/.test(name)) throw new Error(`Invalid integration name: ${name}`);
  const icon = brandedLogos[directory] ?? pinnedBrandedLogos[directory];
  if (!icon) {
    const fallback = fallbackIntegrationLogo(directory, name);
    return fallback;
  }
  const variants = logoVariants(icon);
  const light = `url("${logoURL(variants.light)}")`;
  let dark = 'var(--integration-light)';
  if (variants.dark !== variants.light) dark = `url("${logoURL(variants.dark)}")`;
  const rule = `.integration-icon[data-integration="${name}"]{--integration-light:${light};--integration-dark:${dark};mask:none;background:transparent var(--integration-light) center/contain no-repeat}`;
  return rule;
}

function fallbackIntegrationLogo(directory, name) {
  const slug = simpleLogoAliases[directory] ?? directory;
  const icon = simpleIcons.icons[slug] ?? drawnLogos[directory] ?? lucideLogo(directory);
  if (icon) {
    const image = simpleLogoImage(icon);
    const rule = `.integration-icon[data-integration="${name}"]{--un-icon:${image};color:inherit}`;
    return rule;
  }
  const source = logoSources[directory];
  if (!source) return '';
  const image = `url("${source}")`;
  const rule = `.integration-icon[data-integration="${name}"]{--un-icon:${image};color:inherit}`;
  return rule;
}

function lucideLogo(directory) {
  const name = lucideLogos[directory];
  if (!name) return undefined;
  const icon = lucide.icons[name];
  if (!icon) throw new Error(`Unknown Lucide icon ${name} for ${directory}`);
  const logo = { ...icon, width: lucide.width, height: lucide.height };
  return logo;
}

function logoURL(route) {
  if (route.startsWith('https://')) return route;
  const url = `${svglBase}${route}.svg`;
  return url;
}

function simpleLogoImage(icon) {
  const width = icon.width ?? simpleIcons.width;
  const height = icon.height ?? simpleIcons.height;
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}">${icon.body}</svg>`;
  const encoded = Buffer.from(svg).toString('base64');
  const image = `url("data:image/svg+xml;base64,${encoded}")`;
  return image;
}

function logoVariants(route) {
  if (typeof route === 'string') {
    const variants = { light: route, dark: route };
    return variants;
  }
  return route;
}

function integrationLogoThemes() {
  const config = JSON.parse(readFileSync(themeFile, 'utf8'));
  const darkThemes = config.themes.filter(theme => theme.scheme === 'dark');
  const selectors = darkThemes.map(theme => `[data-theme="${theme.id}"] .integration-icon`);
  const dark = '{background-image:var(--integration-dark)}';
  const css = `${selectors.join(',')}${dark}\n@media(prefers-color-scheme:dark){:root:not([data-theme]) .integration-icon${dark}}`;
  return css;
}
