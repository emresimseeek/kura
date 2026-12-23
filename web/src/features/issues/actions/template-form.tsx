import { useState } from "react";
import { toast } from "sonner";
import { useIssueTemplates, useSaveIssueTemplate } from "@/api/issue-templates";
import { limits } from "@/api/limits";
import type { Issue } from "@/api/types";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  DialogBody,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { t } from "@/i18n";

/** As the server compares names: without case and without spaces that nobody sees. */
const same = (a: string, b: string) => tidy(a).toLowerCase() === tidy(b).toLowerCase();
const tidy = (name: string) => name.trim().replace(/\s+/g, " ");

/** Saves an issue with what stands below it. The name of another template replaces that one. */
export function TemplateForm({ issue, onDone }: { issue: Issue; onDone: () => void }) {
  const templates = useIssueTemplates(issue.project_id).data ?? [];
  const save = useSaveIssueTemplate(issue.project_id);
  const [name, setName] = useState(() => [...tidy(issue.title)].slice(0, limits.name).join(""));
  const before = templates.find((item) => same(item.name, name));

  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        save.mutate(
          { issueId: issue.id, name: tidy(name) },
          {
            onSuccess: (saved) => {
              const text = before ? "issues.template.replaced" : "issues.template.saved";
              toast.success(t(text, { name: saved.name }));
              onDone();
            },
          },
        );
      }}
    >
      <DialogHeader>
        <DialogTitle>{t("issues.template.save")}</DialogTitle>
        <DialogDescription>{t("issues.template.keeps")}</DialogDescription>
      </DialogHeader>
      <DialogBody>
        <TextField
          autoFocus
          required
          autoComplete="off"
          label={t("issues.template.name")}
          description={before && t("issues.template.replace", { name: before.name })}
          maxLength={limits.name}
          value={name}
          onFocus={(event) => event.target.select()}
          onChange={(event) => {
            if (save.isError) save.reset();
            setName(event.target.value);
          }}
        />
        <p className="text-muted-foreground">{t("issues.template.pictures")}</p>
      </DialogBody>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending} disabled={!tidy(name)}>
          {t(before ? "issues.template.replaceSubmit" : "issues.template.submit")}
        </Button>
      </DialogFooter>
    </form>
  );
}
