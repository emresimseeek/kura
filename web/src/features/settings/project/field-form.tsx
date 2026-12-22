import { useState } from "react";
import { useSaveField } from "@/api/projects";
import type { CustomField, CustomFieldType, FieldValue } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { TextAreaField, TextField } from "@/components/text-field";
import { Field, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { UserPicker } from "@/components/user-picker";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { CheckRow, Form, SelectField } from "../components/form";

const types: CustomFieldType[] = [
  "text",
  "number",
  "date",
  "checkbox",
  "select",
  "multi_select",
  "user",
  "url",
];

const lines = (text: string) => [
  ...new Set(
    text
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean),
  ),
];

export function FieldForm({ field, onDone }: { field: CustomField | null; onDone: () => void }) {
  const save = useSaveField(useProject().id);
  const [name, setName] = useState(field?.name ?? "");
  const [type, setType] = useState<CustomFieldType>(field?.type ?? "text");
  const [optionText, setOptionText] = useState(field?.options.join("\n") ?? "");
  const [hidden, setHidden] = useState(field?.hidden_options ?? []);
  const [value, setValue] = useState<FieldValue>(field?.default_value ?? null);
  const [required, setRequired] = useState(field?.required ?? false);
  const choice = type === "select" || type === "multi_select";
  const options = lines(optionText);

  const submit = async () => {
    await save.mutateAsync({
      id: field?.id,
      name,
      // The type cannot change afterwards.
      type: field ? undefined : type,
      options: choice ? options : undefined,
      hidden_options: choice && field ? hidden.filter((item) => options.includes(item)) : undefined,
      // "" clears, null would count as not sent.
      default_value: value ?? "",
      required,
    });
    onDone();
  };

  return (
    <Form onSubmit={submit} submitLabel={t("settings.fields.save")} pending={save.isPending}>
      <TextField
        label={t("settings.name")}
        required
        maxLength={60}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <SelectField
        label={t("settings.type")}
        value={type}
        disabled={field !== null}
        options={types.map((item) => ({ value: item, label: t(`settings.fields.type.${item}`) }))}
        onChange={(next) => {
          setType(next as CustomFieldType);
          setValue(null);
        }}
      />
      {choice && (
        <TextAreaField
          label={t("settings.fields.options")}
          required
          value={optionText}
          onChange={(event) => setOptionText(event.target.value)}
        />
      )}
      {choice && field && (
        <FieldSet className="gap-2">
          <FieldLegend variant="label">{t("settings.fields.hidden")}</FieldLegend>
          {options.map((option) => (
            <CheckRow
              key={option}
              label={option}
              checked={hidden.includes(option)}
              onChange={(on) =>
                setHidden(on ? [...hidden, option] : hidden.filter((item) => item !== option))
              }
            />
          ))}
        </FieldSet>
      )}
      <DefaultValue type={type} options={options} value={value} onChange={setValue} />
      <CheckRow label={t("settings.fields.required")} checked={required} onChange={setRequired} />
    </Form>
  );
}

function DefaultValue({
  type,
  options,
  value,
  onChange,
}: {
  type: CustomFieldType;
  options: string[];
  value: FieldValue;
  onChange: (value: FieldValue) => void;
}) {
  const workspace = useWorkspace();
  const label = t("settings.fields.default");
  const text = typeof value === "string" || typeof value === "number" ? String(value) : "";
  switch (type) {
    case "checkbox":
      return <CheckRow label={label} checked={value === true} onChange={onChange} />;
    case "select":
      return (
        <SelectField
          label={label}
          value={text}
          onChange={(next) => onChange(next || null)}
          options={[
            { value: "", label: t("common.none") },
            ...options.map((option) => ({ value: option, label: option })),
          ]}
        />
      );
    case "multi_select": {
      const chosen = Array.isArray(value) ? value : [];
      return (
        <FieldSet className="gap-2">
          <FieldLegend variant="label">{label}</FieldLegend>
          {options.map((option) => (
            <CheckRow
              key={option}
              label={option}
              checked={chosen.includes(option)}
              onChange={(on) =>
                onChange(on ? [...chosen, option] : chosen.filter((item) => item !== option))
              }
            />
          ))}
        </FieldSet>
      );
    }
    case "date":
      return (
        <Field>
          <FieldLabel>{label}</FieldLabel>
          <DatePicker label={label} value={text || null} onChange={onChange} />
        </Field>
      );
    case "user":
      return (
        <Field>
          <FieldLabel>{label}</FieldLabel>
          <UserPicker
            workspaceId={workspace.id}
            label={label}
            value={text || null}
            onChange={onChange}
            allowNone
          />
        </Field>
      );
    default:
      return (
        <TextField
          label={label}
          type={type === "number" ? "number" : type === "url" ? "url" : "text"}
          step="any"
          value={text}
          onChange={(event) => {
            const next = event.target.value;
            onChange(next === "" ? null : type === "number" ? Number(next) : next);
          }}
        />
      );
  }
}
