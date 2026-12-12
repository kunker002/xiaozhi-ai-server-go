import type {ComponentProps} from 'react';
import type {Theme} from '@astryxdesign/core/theme';

type ThemeValue = ComponentProps<typeof Theme>['theme'];
export declare const themes: Record<string, ThemeValue>;
export declare const defaultThemeSlug: string;
export declare const themeModes: Record<string, 'light' | 'dark' | undefined>;
