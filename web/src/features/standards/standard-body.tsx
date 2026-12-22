import { useId } from "react";
import type { StandardSection, StandardSectionInput } from "@/api/types";
import { Editor, Markdown } from "@/components/editor";
import { Checkbox } from "@/components/ui/checkbox";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { t } from "@/i18n";
import { sectionKey, sectionsOfBody } from "./sections";

/** The keys of the headings that a standard or a template requires. */
export const requiredKeys = (sections: StandardSection[] = []): ReadonlySet<string> =>
  new Set(sections.filter((item) => item.required).map((item) => sectionKey(item.heading)));

/** The headings of a body that can be required, and whether each one is there only once. */
function headingsOf(body: string, required: ReadonlySet<string>) {
  const sections = sectionsOfBody(body, (key) => required.has(key));
  const keys = sections.map((section) => sectionKey(section.heading));
  return sections.flatMap((section, index) => {
    const key = keys[index];
    if (!key || keys.indexOf(key) !== index) return [];
    return [{ ...section, key, twice: keys.lastIndexOf(key) !== index }];
  });
}

/** What to send. Headings that are left out are not required. */
export function requiredSections(
  body: string,
  required: ReadonlySet<string>,
): StandardSectionInput[] {
  return headingsOf(body, required)
    .filter((section) => section.required && !section.twice)
    .map(({ heading }) => ({ heading, required: true }));
}

/** The Markdown of a standard or a template, with a look at what people will see. */
export function BodyField({
  label,
  value,
  onChange,
  onUpload,
  workspaceId,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  onUpload?: (file: File) => Promise<{ url: string; name: string }>;
  workspaceId: string;
}) {
  const id = useId();
  return (
    <fieldset aria-labelledby={id} className="min-w-0">
      <Tabs defaultValue="edit" className="gap-2">
        <div className="flex items-center justify-between gap-2">
          <span id={id} className="font-medium">
            {label}
          </span>
          <TabsList>
            <TabsTrigger value="edit">{t("standards.form.edit")}</TabsTrigger>
            <TabsTrigger value="preview">{t("standards.form.preview")}</TabsTrigger>
          </TabsList>
        </div>
        <TabsContent
          value="edit"
          className="rounded-lg border border-input p-3 focus-within:border-ring keyboard:has-[[contenteditable]:focus-visible]:ring-1 keyboard:has-[[contenteditable]:focus-visible]:ring-ring keyboard:has-[[contenteditable]:focus-visible]:ring-inset"
        >
          <Editor
            value={value}
            onChange={onChange}
            onUpload={onUpload}
            workspaceId={workspaceId}
            placeholder={label}
          />
        </TabsContent>
        <TabsContent value="preview" className="min-h-40 rounded-lg border p-3">
          {value.trim() ? (
            <Markdown value={value} workspaceId={workspaceId} />
          ) : (
            <p className="text-muted-foreground">{t("standards.form.previewEmpty")}</p>
          )}
        </TabsContent>
      </Tabs>
    </fieldset>
  );
}

/** Chooses which headings of a body must have text of their own. */
export function RequiredSections({
  body,
  required,
  onChange,
  disabled,
}: {
  body: string;
  required: ReadonlySet<string>;
  onChange: (required: ReadonlySet<string>) => void;
  disabled?: boolean;
}) {
  const headings = headingsOf(body, required);
  return (
    <RequiredList
      title={t("standards.form.sections")}
      hint={t(headings.length > 0 ? "standards.form.sectionsHint" : "standards.form.noSections")}
      items={headings.map((item) => ({
        value: item.key,
        label: item.heading,
        checked: item.required && !item.twice,
        note: item.twice ? t("standards.form.twice") : undefined,
        disabled: disabled || item.twice,
      }))}
      onChange={(key, on) => {
        const next = new Set(required);
        if (on) next.add(key);
        else next.delete(key);
        onChange(next);
      }}
    />
  );
}

interface RequiredItem {
  value: string;
  label: string;
  checked: boolean;
  note?: string;
  disabled?: boolean;
}

export function RequiredList({
  title,
  hint,
  items,
  onChange,
}: {
  title: string;
  hint?: string;
  items: RequiredItem[];
  onChange: (value: string, required: boolean) => void;
}) {
  const id = useId();
  return (
    <fieldset aria-labelledby={id} className="grid min-w-0 gap-1.5">
      <span id={id} className="font-medium">
        {title}
      </span>
      {hint && <p className="text-muted-foreground">{hint}</p>}
      {items.length > 0 && (
        <div className="grid gap-x-6 sm:grid-cols-2">
          {items.map((item) => (
            <RequiredRow key={item.value} item={item} onChange={onChange} />
          ))}
        </div>
      )}
    </fieldset>
  );
}

function RequiredRow({
  item,
  onChange,
}: {
  item: RequiredItem;
  onChange: (value: string, required: boolean) => void;
}) {
  const id = useId();
  return (
    <div className="flex min-h-8 min-w-0 items-center gap-2">
      <Checkbox
        id={id}
        checked={item.checked}
        disabled={item.disabled}
        onCheckedChange={(on) => onChange(item.value, on === true)}
      />
      <label htmlFor={id} className="min-w-0 break-words py-1">
        {item.label}
        {item.note && <span className="block text-muted-foreground text-xs">{item.note}</span>}
      </label>
    </div>
  );
}
