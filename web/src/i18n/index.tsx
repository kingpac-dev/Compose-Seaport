import React, { createContext, useContext, useState } from 'react';
import { en, type TranslationDict } from './en';
import { th } from './th';

export type Locale = 'en' | 'th';

interface I18nCtx {
  locale: Locale;
  setLocale: (loc: Locale) => void;
  t: TranslationDict;
}

const Ctx = createContext<I18nCtx>({
  locale: 'en',
  setLocale: () => {},
  t: en,
});

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => {
    const saved = localStorage.getItem('seaport_locale');
    return saved === 'th' ? 'th' : 'en';
  });

  const setLocale = (loc: Locale) => {
    localStorage.setItem('seaport_locale', loc);
    setLocaleState(loc);
  };

  const t = locale === 'th' ? th : en;
  return React.createElement(Ctx.Provider, { value: { locale, setLocale, t } }, children);
}

export function useI18n() {
  return useContext(Ctx);
}
