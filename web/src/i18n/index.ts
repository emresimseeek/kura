import { persisted } from "@/lib/persisted";
import type { en } from "./en";
import type { Plural, Translation, VariablesOf } from "./types";

export const locales = ["en", "tr"] as const;
export type Locale = (typeof locales)[number];

type Messages = typeof en;
type Area = keyof Messages;

/** "area.key", for example "common.save". */
export type MessageKey = {
  [A in Area]: `${A}.${keyof Messages[A] & string}`;
}[Area];

type MessageAt<Key> = Key extends `${infer A extends Area}.${infer Name}`
  ? Name extends keyof Messages[A]
    ? Messages[A][Name]
    : never
  : never;

type Variables<Key> = {
  [Name in VariablesOf<MessageAt<Key>>]: Name extends "count" ? number : string | number;
};

type Arguments<Key> = [VariablesOf<MessageAt<Key>>] extends [never]
  ? []
  : [variables: Variables<Key>];

type Texts = { [A in Area]: Translation<Messages[A]> };

/** Each language is a file of its own, and only the one in use is loaded. */
const load: Record<Locale, () => Promise<Texts>> = {
  en: () => import("./en").then((file) => file.en),
  tr: () => import("./tr").then((file) => file.tr),
};
const messages: Partial<Record<Locale, Texts>> = {};
/** The last language that was loaded, for the time until another one is. */
let loaded: Locale | undefined;

const stored = persisted<string>("locale", "");

function isLocale(value: string): value is Locale {
  return (locales as readonly string[]).includes(value);
}

function wantedLocale(): Locale {
  const chosen = stored.get();
  if (isLocale(chosen)) return chosen;
  return navigator.language.toLowerCase().startsWith("tr") ? "tr" : "en";
}

/** Call it before the first text is shown. */
export async function loadLocale(locale = wantedLocale()) {
  messages[locale] ??= await load[locale]();
  loaded = locale;
}

export function getLocale(): Locale {
  const wanted = wantedLocale();
  // Another tab can choose a language that this one has not loaded.
  return messages[wanted] ? wanted : (loaded ?? wanted);
}

/** Switches the language. The app is rendered again from the top, so t() needs no hook. */
export function setLocale(locale: string) {
  if (!isLocale(locale) || locale === stored.get()) return;
  if (messages[locale]) {
    stored.set(locale);
    return;
  }
  loadLocale(locale).then(
    () => stored.set(locale),
    () => {}, // The language stays, and the next visit tries again.
  );
}

export function useLocale(): Locale {
  stored.use();
  return getLocale();
}

/**
 * Text in the current language. Call it while rendering or in an event handler, not at the top
 * of a module, or the text stays in the language the page was opened with.
 */
export function t<Key extends MessageKey>(key: Key, ...args: Arguments<Key>): string {
  const locale = getLocale();
  const dot = key.indexOf(".");
  const area = messages[locale]?.[key.slice(0, dot) as Area] as
    | Record<string, string | Plural>
    | undefined;
  const message = area?.[key.slice(dot + 1)] ?? key;
  const variables = (args[0] ?? {}) as Record<string, string | number>;

  let text: string;
  if (typeof message === "string") {
    text = message;
  } else {
    const form = new Intl.PluralRules(locale).select(Number(variables.count));
    text = form === "one" ? message.one : message.other;
  }
  return text.replace(/\{(\w+)\}/g, (whole, name: string) => {
    const value = variables[name];
    if (value === undefined) return whole;
    return typeof value === "number" ? value.toLocaleString(locale) : value;
  });
}
