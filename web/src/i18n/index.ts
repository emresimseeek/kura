import { persisted } from "@/lib/persisted";
import type { en } from "./en";
import type { Plural, Translation, VariablesOf } from "./types";

export const locales = ["en", "tr"] as const;
export type Locale = (typeof locales)[number];
/** Each in its own language, so that everybody finds theirs. */
export const localeNames: Record<Locale, string> = { en: "English", tr: "Türkçe" };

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
  tr: async () => {
    const [{ tr }, { details, noNextDetails, releaseStallDetails, standardFieldDetails }] =
      await Promise.all([import("./tr"), import("./tr/details")]);
    serverTexts.tr = details;
    serverFieldTexts.tr = standardFieldDetails;
    noNextTexts.tr = noNextDetails;
    releaseStallTexts.tr = releaseStallDetails;
    return tr;
  },
};
/** What the server says in English, in the other languages. */
const serverTexts: Partial<Record<Locale, Record<string, string>>> = {};
/** Built-in field names used inside standard_unmet messages, in the other languages. */
const serverFieldTexts: Partial<Record<Locale, Record<string, string>>> = {};
const noNextTexts: Partial<Record<Locale, Record<string, string>>> = {};
const releaseStallTexts: Partial<Record<Locale, Record<string, string>>> = {};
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

/** Starts what the server says about one value of a request, like "body.title: expected string". */
const located = /^(?:body|query|path|header)\b[^: ]*: /;

/** Such texts, joined with "; ", with the name of each field. */
function translateFields(detail: string): string | undefined {
  const found = new Map<string, string>();
  for (const part of detail.split(/; (?=(?:body|query|path|header)\b[^: ]*: )/)) {
    const place = located.exec(part)?.[0] ?? "";
    let problem = part.slice(place.length);
    // The last name says the most: "body.change.label_ids[0]" is about label_ids.
    let name = [...place.matchAll(/\.(\w+)/g)].at(-1)?.[1];
    const absent = /^expected required property (\S+) to be present$/.exec(problem);
    if (absent) {
      name = absent[1];
      problem = "expected to be present";
    }
    // A number that is too large, for example.
    name ??= /struct field \S*\.(\w+) of type/.exec(problem)?.[1];
    if (!name || found.has(name)) continue;
    const words = name.charAt(0).toUpperCase() + name.slice(1).replaceAll("_", " ");
    const text = translateDetail(problem) ?? translateDetail("not valid");
    found.set(name, `${translateDetail(words) ?? name}: ${text}`);
  }
  return found.size > 0 ? [...found.values()].join("; ") : undefined;
}

/** Starts what a standard_unmet refusal says about missing sections or fields. */
const missingStart = /^Missing (?:sections|fields): /;
const missingSplit =
  /\. (?=Missing (?:sections|fields): |Fill in what is missing on the issue$|Give (?:start_date|due_date)(?: and due_date)? in the same call: )/;

/** Translates standard_unmet refusals (new and stored), mapping only built-in field names. */
function translateMissing(
  detail: string,
  texts: Record<string, string>,
  fieldTexts: Record<string, string> | undefined,
): string | undefined {
  const parts = detail.split(missingSplit);
  const translated: string[] = [];
  for (const part of parts) {
    if (part.startsWith("Missing fields: ")) {
      const template = texts["Missing fields: {x}"];
      if (!template) return undefined;
      const fields = part
        .slice("Missing fields: ".length)
        .split(", ")
        .map((name) => (fieldTexts && Object.hasOwn(fieldTexts, name) ? fieldTexts[name] : name))
        .join(", ");
      translated.push(template.replace("{x}", () => fields));
    } else if (part.startsWith("Missing sections: ")) {
      const template = texts["Missing sections: {x}"];
      if (!template) return undefined;
      translated.push(template.replace("{x}", () => part.slice("Missing sections: ".length)));
    } else {
      const exact = Object.hasOwn(texts, part) ? texts[part] : undefined;
      if (!exact) return undefined;
      translated.push(exact);
    }
  }
  return translated.join(". ");
}

function matchTable(
  detail: string,
  texts: Record<string, string>,
  resolve: (value: string) => string,
): string | undefined {
  const exact = Object.hasOwn(texts, detail) ? texts[detail] : undefined;
  if (exact) return exact;
  // The longest pattern says the most: "Unknown field {x}" comes before "Unknown {x}".
  const patterns = Object.keys(texts)
    .filter((text) => text.includes("{"))
    .sort((a, b) => b.length - a.length);
  for (const pattern of patterns) {
    const names = [...pattern.matchAll(/\{(\w)\}/g)].map((match) => match[1] ?? "");
    const shape = pattern
      .split(/\{\w\}/)
      .map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
    // The first name ends as soon as it can: "Done. 1 box is still open" is no status.
    const found = new RegExp(`^${shape.join("(.+?)")}$`, "s").exec(detail);
    if (!found) continue;
    return (texts[pattern] ?? "").replace(/\{(\w)\}/g, (_, name: string) => {
      const value = found[names.indexOf(name) + 1] ?? "";
      return resolve(value);
    });
  }
  return undefined;
}

const noNextPrefix = "No next event: ";

function translateNoNextParts(rest: string, texts: Record<string, string>): string | undefined {
  const resolve = (value: string) =>
    Object.hasOwn(texts, value) ? (texts[value] ?? value) : value;
  const parts = rest.split(", ");
  const translated = parts.map((part) => matchTable(part, texts, resolve));
  return translated.includes(undefined) ? undefined : translated.join(", ");
}

const releaseStallPrefix = "Open tasks waiting on outside blockers: ";
const releaseStallEntry = /^([A-Za-z0-9_]+-\d+) \(blocked by ([^()]+)\)$/;
const releaseStallKey = /^[A-Za-z0-9_]+-\d+$/;
const releaseStallHidden = /^(\d+) hidden blockers?$/;
const releaseStallMoreSuffix = /, and (\d+) more$/;
const releaseStallAndMore = /^and (\d+) more$/;

function translateReleaseStallDetail(
  rest: string,
  texts: Record<string, string>,
): string | undefined {
  let body = rest;
  let outerMore: string | undefined;
  const outerMatch = releaseStallMoreSuffix.exec(body);
  if (outerMatch) {
    outerMore = outerMatch[1];
    body = body.slice(0, outerMatch.index);
  }
  if (!body.endsWith(")")) return undefined;
  const rawEntries = body.split("), ");
  const translatedEntries: string[] = [];
  for (let i = 0; i < rawEntries.length; i++) {
    const raw = rawEntries[i];
    if (!raw) return undefined;
    const entry = i < rawEntries.length - 1 ? `${raw})` : raw;
    const match = releaseStallEntry.exec(entry);
    if (!match?.[1] || !match[2]) return undefined;
    const key = match[1];
    const tokens = match[2].split(", ");
    let innerMore: string | undefined;
    const last = tokens[tokens.length - 1];
    const moreMatch = last ? releaseStallAndMore.exec(last) : null;
    if (moreMatch && tokens.length > 1) {
      innerMore = moreMatch[1];
      tokens.pop();
    }
    const translatedTokens: string[] = [];
    for (const tok of tokens) {
      if (releaseStallKey.test(tok)) {
        translatedTokens.push(tok);
        continue;
      }
      const hiddenMatch = releaseStallHidden.exec(tok);
      if (hiddenMatch?.[1]) {
        const tmpl = hiddenMatch[1] === "1" ? texts.hiddenOne : texts.hiddenMany;
        if (!tmpl) return undefined;
        translatedTokens.push(tmpl.replace("{x}", hiddenMatch[1]));
        continue;
      }
      return undefined;
    }
    let blockerText = translatedTokens.join(", ");
    if (innerMore && texts.more) {
      blockerText = texts.more.replace("{x}", blockerText).replace("{y}", innerMore);
    }
    if (!texts.entry) return undefined;
    translatedEntries.push(texts.entry.replace("{x}", key).replace("{y}", blockerText));
  }
  let joined = translatedEntries.join(", ");
  if (outerMore && texts.more) {
    joined = texts.more.replace("{x}", joined).replace("{y}", outerMore);
  }
  return texts.prefix ? texts.prefix.replace("{x}", joined) : undefined;
}

/**
 * A detail of the server in the current language, or undefined when it has no translation. "{x}"
 * in the list of a language stands for a name or value.
 */
export function translateDetail(detail: string): string | undefined {
  const locale = getLocale();
  const texts = locale === "en" ? undefined : serverTexts[locale];
  if (locale === "en") return detail;
  if (!texts) return undefined;
  if (located.test(detail)) return translateFields(detail);
  if (missingStart.test(detail)) return translateMissing(detail, texts, serverFieldTexts[locale]);
  if (detail.startsWith(noNextPrefix)) {
    const parts = noNextTexts[locale];
    if (!parts) return undefined;
    const translatedRest = translateNoNextParts(detail.slice(noNextPrefix.length), parts);
    if (!translatedRest) return undefined;
    const template = texts["No next event: {x}"];
    return template ? template.replace("{x}", translatedRest) : undefined;
  }
  if (detail.startsWith(releaseStallPrefix)) {
    const stallTexts = releaseStallTexts[locale];
    return stallTexts
      ? translateReleaseStallDetail(detail.slice(releaseStallPrefix.length), stallTexts)
      : undefined;
  }
  const matched = matchTable(detail, texts, (value) => translateDetail(value) ?? value);
  if (matched) return matched;
  // Several reasons in a row. They are translated when all of them can be.
  const parts = detail.split(". ");
  if (parts.length === 1) return undefined;
  const translated = parts.map(translateDetail);
  return translated.includes(undefined) ? undefined : translated.join(". ");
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
