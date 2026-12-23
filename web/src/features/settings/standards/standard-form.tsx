import { type FormEvent, useId, useState } from "react";
import { useDraftUpload } from "@/api/issue-extras";
import type { CustomField, DoneRule, Standard, StandardField, StandardInput } from "@/api/types";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { DialogBody, DialogFooter } from "@/components/ui/dialog";
import { useWorkspace } from "@/features/shell";
import {
  BodyField,
  RequiredList,
  RequiredSections,
  requiredKeys,
  requiredSections,
} from "@/features/standards";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { standardFieldName, standardFields } from "@/lib/standard-fields";
import { CheckRow } from "../components/form";

/** A custom field of the workspace is known by its name. */
export function fieldLabel(name: string, customFields?: CustomField[]): string {
  return standardFieldName(name, customFields) ?? name.replace(/^field:/, "");
}

const doneRules: DoneRule[] = ["checked", "boxes", "code", "other"];

interface StandardFormProps {
  /** Keeps the text when the dialog is closed by accident. */
  draftName: string;
  standard: Standard;
  /** Custom fields that can be required: "field:" and an ID or a name. */
  customFields: { value: StandardField; label: string }[];
  /** Only a standard of the workspace has a name of its own. */
  typeName?: { value: string; known: string[] };
  /** Whether merged code can be asked for. Undefined where only some projects have a repository, or
   * where nobody can say. */
  hasRepository?: boolean;
  /** The mutation that saves it. */
  save: { isPending: boolean; error: unknown };
  onSave: (input: StandardInput & { type_name?: string }, onSuccess: () => void) => void;
  onDone: () => void;
}

export function StandardForm({
  draftName,
  standard,
  customFields,
  typeName,
  hasRepository,
  save,
  onSave,
  onDone,
}: StandardFormProps) {
  const workspace = useWorkspace();
  const { upload } = useDraftUpload(workspace.id);
  const [draft, setDraft] = useDraft<string>(draftName);
  const [name, setName] = useState(typeName?.value ?? "");
  const [required, setRequired] = useState(() => requiredKeys(standard.sections));
  const [fields, setFields] = useState(standard.fields);
  const [done, setDone] = useState(standard.done);
  const [newOnly, setNewOnly] = useState(standard.asks_from !== null);
  const knownId = useId();
  const body = draft ?? standard.body;

  const options = [
    ...standardFields.map((value) => ({ value, label: fieldLabel(value) })),
    ...customFields,
    // A field that no project has any more can still be taken out.
    ...standard.fields
      .filter(
        (value) =>
          value.startsWith("field:") && !customFields.some((option) => option.value === value),
      )
      .map((value) => ({ value, label: fieldLabel(value) })),
  ];
  // A rule that was set stays in sight, also after the repository is gone.
  const rules = doneRules.filter(
    (rule) => rule !== "code" || hasRepository !== false || standard.done.includes(rule),
  );
  const discard = () => {
    setDraft(null);
    onDone();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    onSave(
      {
        ...(typeName && { type_name: name.trim() }),
        body,
        sections: requiredSections(body, required),
        fields,
        done,
        new_only: newOnly,
      },
      discard,
    );
  };

  return (
    <form onSubmit={submit} className="contents">
      <DialogBody>
        {typeName && (
          <>
            <TextField
              label={t("standards.form.type")}
              description={t("standards.form.typeHint")}
              required
              maxLength={80}
              autoComplete="off"
              list={knownId}
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
            <datalist id={knownId}>
              {typeName.known.map((known) => (
                <option key={known} value={known} />
              ))}
            </datalist>
          </>
        )}
        <BodyField
          label={t("standards.form.body")}
          value={body}
          onChange={setDraft}
          onUpload={upload}
          workspaceId={workspace.id}
        />
        <RequiredSections body={body} required={required} onChange={setRequired} />
        <RequiredList
          title={t("standards.form.fields")}
          items={options.map((option) => ({ ...option, checked: fields.includes(option.value) }))}
          onChange={(value, on) =>
            setFields(
              options
                .map((option) => option.value)
                .filter((item) => (item === value ? on : fields.includes(item))),
            )
          }
        />
        <RequiredList
          title={t("standards.form.done")}
          hint={t("standards.form.doneHint")}
          items={rules.map((rule) => ({
            value: rule,
            label: t(`standards.form.done.${rule}`),
            checked: done.includes(rule),
            note: rule === "code" && !hasRepository ? t("standards.form.done.codeHint") : undefined,
          }))}
          onChange={(value, on) =>
            setDone(doneRules.filter((rule) => (rule === value ? on : done.includes(rule))))
          }
        />
        <CheckRow
          label={t("standards.form.newOnly")}
          description={
            newOnly && standard.asks_from !== null
              ? t("standards.form.newOnlySince", { date: formatDateTime(standard.asks_from) })
              : t("standards.form.newOnlyHint")
          }
          checked={newOnly}
          onChange={setNewOnly}
        />
      </DialogBody>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={discard}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending}>
          {t("standards.form.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
