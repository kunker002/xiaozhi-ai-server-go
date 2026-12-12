import {defineTheme} from '@astryxdesign/core/theme';
import {neutralTheme} from '@astryxdesign/theme-neutral';

/**
 * Light console theme modeled on the CRM dashboard design:
 * a pale blue-gray page, white sidebar and cards, a soft blue accent,
 * rounded corners and low, cool-tinted shadows.
 */
export const colorModes = ['light'] as const;

const ink = '#1B2A4A';
const ink2 = '#4A5873';
const muted = '#5B6B85';
const accent = '#2F62E8';
const accentHover = '#1F47B8';
const accentTint = '#EAF0FE';
const page = '#F4F7FC';
const line = '#E6ECF5';
const lineCard = '#E8EEF6';
const sansStack =
  '"PingFang SC", "Hiragino Sans GB", "Noto Sans SC", "Microsoft YaHei", -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif';

export const crmTheme = defineTheme({
  name: 'crm',
  extends: neutralTheme,

  typography: {
    scale: {base: 14, ratio: 1.2},
    body: {family: 'Inter Variable', fallbacks: sansStack},
    heading: {
      family: 'Inter Variable',
      fallbacks: sansStack,
      weight: 'semibold',
      weights: {1: 'bold', 2: 'bold'},
    },
    code: {
      family: 'ui-monospace',
      fallbacks: '"SF Mono", Monaco, Consolas, "Liberation Mono", "Courier New", monospace',
    },
  },

  radius: {base: 4, multiplier: 2},

  tokens: {
    '--color-background-body': page,
    '--color-background-surface': '#FFFFFF',
    '--color-background-card': '#FFFFFF',
    '--color-background-popover': '#FFFFFF',
    '--color-background-muted': '#F2F5FB',

    '--color-accent': accent,
    '--color-accent-muted': accentTint,
    '--color-on-accent': '#FFFFFF',
    '--color-text-accent': accent,
    '--color-icon-accent': accent,
    '--focus-outline-color': accent,

    '--color-neutral': '#1E3C780F',
    '--color-overlay': '#1B2A4A66',
    '--color-overlay-hover': '#2F62E80D',
    '--color-overlay-pressed': '#2F62E81A',
    '--color-tint-hover': '#1E3C78',

    '--color-text-primary': ink,
    '--color-text-secondary': muted,
    '--color-text-disabled': '#A3AEC2',
    '--color-icon-primary': ink,
    '--color-icon-secondary': '#6B7890',
    '--color-icon-disabled': '#A3AEC2',

    '--color-info': accent,
    '--color-info-muted': accentTint,
    '--color-on-info': '#FFFFFF',
    '--color-text-info': '#2350C8',
    '--color-on-info-muted': '#2350C8',
    '--color-success': '#1F8A4C',
    '--color-text-success': '#1F7A45',
    '--color-warning': '#E08436',
    '--color-on-warning': '#FFFFFF',
    '--color-warning-muted': '#FDEEE2',
    '--color-text-warning': '#A4510F',
    '--color-on-warning-muted': '#A4510F',

    '--color-border': lineCard,
    '--color-border-emphasized': '#D5DEEC',
    '--color-border-control': '#8C99AE',
    '--color-skeleton': '#E3EAF6',
    '--color-track': '#DCE6FB',
    '--color-shadow': '#14285A14',

    '--color-background-blue': accentTint,
    '--color-border-blue': '#9DB8F5',
    '--color-icon-blue': accent,
    '--color-text-blue': '#2350C8',

    '--radius-element': '10px',
    '--radius-container': '16px',

    '--text-heading-1-size': '1.5rem',
    '--text-heading-1-weight': 'var(--font-weight-bold)',

    '--shadow-low': '0 1px 2px #14285A0A, 0 4px 14px #14285A0A',
    '--shadow-med': '0 6px 18px #1E3C781A',
    '--shadow-high': '0 12px 32px #1E3C7824',
  },

  components: {
    'app-shell': {
      base: {backgroundColor: page},
    },
    // The main area sits on the pale page color; cards and dialogs bring their own white.
    'layout-content': {
      base: {backgroundColor: 'transparent'},
    },
    'app-shell-sidenav': {
      base: {
        backgroundColor: '#FFFFFF',
        borderRight: `1px solid ${line}`,
      },
    },
    'side-nav': {
      base: {backgroundColor: '#FFFFFF'},
    },
    'side-nav-item': {
      base: {
        borderRadius: '10px',
        color: ink2,
        ':hover': {backgroundColor: '#EEF3FD', color: ink},
      },
      selected: {
        backgroundColor: accentTint,
        color: accent,
        fontWeight: 'var(--font-weight-semibold)',
        ':hover': {backgroundColor: accentTint, color: accent},
      },
    },
    card: {
      base: {
        borderRadius: '16px',
        padding: 'var(--spacing-5)',
        border: `1px solid ${lineCard}`,
        boxShadow: 'var(--shadow-low)',
      },
    },
    button: {
      base: {borderRadius: '12px', fontWeight: 'var(--font-weight-semibold)'},
      'variant:primary': {
        boxShadow: '0 4px 12px #2F62E840',
        ':hover': {backgroundColor: accentHover},
      },
      'variant:secondary': {
        backgroundColor: '#FFFFFF',
        border: '1px solid #E3E9F3',
        color: ink,
      },
    },
  },
});
