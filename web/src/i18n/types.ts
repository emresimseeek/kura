/** A text that depends on {count}. Turkish usually needs one form, then a plain string is enough. */
export interface Plural {
  one: string;
  other: string;
}

/** What a translation must provide: the same keys as English, no more and no fewer. */
export type Translation<English> = { [Key in keyof English]: string | Plural };

type NamesIn<Text> = Text extends `${string}{${infer Name}}${infer Rest}`
  ? Name | NamesIn<Rest>
  : never;

type TextOf<Message> = Message extends Plural ? Message["one"] | Message["other"] : Message;

/** The {names} in a message. A plural always takes count. */
export type VariablesOf<Message> =
  | NamesIn<TextOf<Message>>
  | (Message extends Plural ? "count" : never);
