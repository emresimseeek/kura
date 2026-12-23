import { useNavigate } from "@tanstack/react-router";
import { Controller, useForm } from "react-hook-form";
import { limits, projectKeyPattern } from "@/api/limits";
import { useCreateProject, useProjects } from "@/api/projects";
import { useCreateWorkspace } from "@/api/workspaces";
import { LabeledChoice } from "@/components/choice";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { t } from "@/i18n";
import { useWorkspace } from "./scope";

/** Call it while rendering, so the texts are in the right language. */
const nameRules = () => ({
  validate: (name: string) => name.trim() !== "" || t("common.required"),
  maxLength: { value: limits.name, message: t("common.tooLong", { count: limits.name }) },
});

const isKey = (key: string) => key === "" || projectKeyPattern.test(key);

interface DialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function CreateWorkspaceDialog({ open, onOpenChange }: DialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <WorkspaceForm onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

function WorkspaceForm({ onDone }: { onDone: () => void }) {
  const navigate = useNavigate();
  const create = useCreateWorkspace();
  const form = useForm({ defaultValues: { name: "" } });

  const submit = form.handleSubmit(async ({ name }) => {
    try {
      const workspace = await create.mutateAsync({ name: name.trim() });
      onDone();
      await navigate({ to: "/w/$slug", params: { slug: workspace.slug } });
    } catch {
      // Shown below from create.error.
    }
  });

  return (
    <form onSubmit={submit} className="contents">
      <DialogHeader>
        <DialogTitle>{t("common.workspace.new")}</DialogTitle>
        <DialogDescription>{t("common.workspace.createDescription")}</DialogDescription>
      </DialogHeader>
      <DialogBody>
        <TextField
          label={t("common.workspace.name")}
          placeholder={t("common.workspace.namePlaceholder")}
          autoComplete="off"
          error={form.formState.errors.name?.message}
          {...form.register("name", nameRules())}
        />
      </DialogBody>
      <FormError error={create.error} />
      <DialogFooter>
        <DialogClose asChild>
          <Button variant="outline">{t("common.cancel")}</Button>
        </DialogClose>
        <Button type="submit" pending={create.isPending}>
          {t("common.workspace.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}

export function CreateProjectDialog({ open, onOpenChange }: DialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <ProjectForm onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

function ProjectForm({ onDone }: { onDone: () => void }) {
  const navigate = useNavigate();
  const workspace = useWorkspace();
  const create = useCreateProject(workspace.id);
  const projects = useProjects(workspace.id).data ?? [];
  const form = useForm({
    defaultValues: { name: "", key: "", source: "" },
  });

  const submit = form.handleSubmit(async ({ name, key, source }) => {
    try {
      const project = await create.mutateAsync({
        name: name.trim(),
        key: key.trim().toUpperCase() || undefined,
        copy_from: source || undefined,
      });
      onDone();
      await navigate({
        to: "/w/$slug/p/$projectKey",
        params: { slug: workspace.slug, projectKey: project.key },
      });
    } catch {
      // Shown below from create.error.
    }
  });

  return (
    <form onSubmit={submit} className="contents">
      <DialogHeader>
        <DialogTitle>{t("common.project.new")}</DialogTitle>
        <DialogDescription>{t("common.project.createDescription")}</DialogDescription>
      </DialogHeader>
      <DialogBody>
        <TextField
          label={t("common.project.name")}
          placeholder={t("common.project.namePlaceholder")}
          autoComplete="off"
          error={form.formState.errors.name?.message}
          {...form.register("name", nameRules())}
        />
        <TextField
          label={t("common.project.key")}
          description={t("common.project.keyHint", { example: "WEB-12" })}
          autoComplete="off"
          spellCheck={false}
          error={form.formState.errors.key?.message}
          {...form.register("key", {
            validate: (key) => isKey(key.trim().toUpperCase()) || t("common.project.keyInvalid"),
          })}
        />
        {projects.length > 0 && (
          <Controller
            name="source"
            control={form.control}
            render={({ field }) => (
              <div className="grid gap-2">
                <LabeledChoice
                  label={t("common.project.copyFrom")}
                  value={field.value}
                  onChange={field.onChange}
                  options={[
                    { value: "", label: t("common.none") },
                    ...projects.map((project) => ({ value: project.id, label: project.name })),
                  ]}
                />
                {field.value && (
                  <p role="status" className="text-muted-foreground">
                    {t("common.project.copyHint")}
                  </p>
                )}
              </div>
            )}
          />
        )}
      </DialogBody>
      <FormError error={create.error} messages={{ exists: t("common.project.keyTaken") }} />
      <DialogFooter>
        <DialogClose asChild>
          <Button variant="outline">{t("common.cancel")}</Button>
        </DialogClose>
        <Button type="submit" pending={create.isPending}>
          {t("common.project.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}
