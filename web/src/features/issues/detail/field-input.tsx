import { ExternalLink } from "lucide-react";
import type { CustomField, FieldValue } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { PersonName } from "@/components/person-name";
import { Checkbox } from "@/components/ui/checkbox";
import { UserAvatar } from "@/components/user-avatar";
import { UserPicker } from "@/components/user-picker";
import { t } from "@/i18n";
import { formatDay, formatNumber } from "@/lib/format";
import { personName } from "@/lib/person";
import type { Lookup } from "../lookup";
import { OptionPicker } from "../picker";
import { none } from "../property-pickers";
import { InlineInput, readNumber, Value } from "./parts";

interface FieldInputProps {
  field: CustomField;
  value: FieldValue | undefined;
  /** Null clears the value. */
  onChange: (value: FieldValue) => void;
  lookup: Lookup;
  editable: boolean;
}

/** Hidden options are only offered where they are already chosen. */
const offered = (field: CustomField, chosen: (string | null)[]) =>
  field.options
    .filter((option) => !field.hidden_options.includes(option) || chosen.includes(option))
    .map((option) => ({ value: option, label: option }));

/** The value of a custom field, with the control that fits its type. */
export function FieldInput({ field, value = null, onChange, lookup, editable }: FieldInputProps) {
  const label = field.name;
  const text = typeof value === "string" ? value : null;

  switch (field.type) {
    case "text":
      if (!editable) return <Value label={label} text={text} editable={false} />;
      return (
        <InlineInput
          label={label}
          value={text ?? ""}
          required={field.required}
          onSave={(next) => onChange(next || null)}
        />
      );
    case "number": {
      const number = typeof value === "number" ? value : null;
      if (!editable) {
        const shown = number === null ? null : formatNumber(number);
        return <Value label={label} text={shown} editable={false} />;
      }
      return (
        <InlineInput
          numeric
          label={label}
          value={number === null ? "" : String(number)}
          required={field.required}
          onSave={(next) => onChange(next ? readNumber(next) : null)}
        />
      );
    }
    case "url":
      return (
        <div className="flex min-h-8 items-center gap-4">
          {editable && (
            <div className="min-w-0 flex-1">
              <InlineInput
                type="url"
                label={label}
                value={text ?? ""}
                placeholder="https://"
                required={field.required}
                onSave={(next) => onChange(next || null)}
              />
            </div>
          )}
          {!editable && !text && <Value label={label} text={null} editable={false} />}
          {text && /^https?:\/\//i.test(text) && (
            <a
              href={text}
              target="_blank"
              rel="noreferrer noopener"
              aria-label={t("issues.fields.open", { name: label })}
              className="flex min-w-0 items-center gap-1.5 text-primary underline decoration-primary/50 underline-offset-4 hover:decoration-primary"
            >
              {!editable && <span className="truncate">{text}</span>}
              <ExternalLink aria-hidden="true" className="size-4 shrink-0" />
            </a>
          )}
        </div>
      );
    case "date": {
      const button = <Value label={label} text={text && formatDay(text)} editable={editable} />;
      if (!editable) return button;
      return (
        <DatePicker
          label={label}
          value={text}
          clearable={!field.required}
          onChange={onChange}
          trigger={button}
        />
      );
    }
    case "checkbox":
      return (
        <div className="flex h-8 items-center">
          <Checkbox
            aria-label={label}
            checked={value === true}
            disabled={!editable}
            onCheckedChange={(checked) => onChange(checked === true)}
          />
        </div>
      );
    case "select": {
      const button = <Value label={label} text={text} editable={editable} />;
      if (!editable) return button;
      const options = offered(field, [text]);
      return (
        <OptionPicker
          label={label}
          options={field.required ? options : [none(t("common.none")), ...options]}
          value={[text ?? ""]}
          onChange={([next]) => onChange(next || null)}
          trigger={button}
        />
      );
    }
    case "multi_select": {
      const chosen = Array.isArray(value) ? value : [];
      const button = <Value label={label} text={chosen.join(", ") || null} editable={editable} />;
      if (!editable) return button;
      return (
        <OptionPicker
          multiple
          label={label}
          options={offered(field, chosen)}
          value={chosen}
          onChange={(next) => onChange(next.length > 0 ? next : null)}
          trigger={button}
        />
      );
    }
    case "user": {
      const user = lookup.user(text);
      const icon = text ? <UserAvatar user={user} size="sm" decorative /> : undefined;
      const button = (
        <Value
          label={label}
          text={text && (user ? personName(user) : t("common.unknownUser"))}
          icon={icon}
          editable={editable}
          nowrap
        >
          {user ? (
            <>
              {icon}
              <PersonName user={user} owner={lookup.owner(user.id)?.short} />
            </>
          ) : undefined}
        </Value>
      );
      if (!editable) return button;
      return (
        <UserPicker
          workspaceId={lookup.workspaceId}
          label={label}
          value={text}
          noneLabel={t("common.none")}
          allowNone={!field.required}
          onChange={onChange}
          trigger={button}
        />
      );
    }
  }
}
