import { zodResolver } from "@hookform/resolvers/zod";
import { useNavigate } from "@tanstack/react-router";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { limits, projectKeyPattern } from "@/api/limits";
import { useCreateProject } from "@/api/projects";
import { useCreateWorkspace } from "@/api/workspaces";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { t } from "@/i18n";
import { useWorkspace } from "./scope";

const name = z
  .string()
  .trim()
  .min(1, { error: () => t("common.required") })
  .max(limits.name, { error: () => t("common.tooLong", { count: limits.name }) });

const workspaceForm = z.object({ name });
const projectForm = z.object({
  name,
  key: z
    .string()
    .trim()
    .toUpperCase()
    .refine((key) => key === "" || projectKeyPattern.test(key), {
      error: () => t("common.project.keyInvalid"),
    }),
});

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
  const form = useForm({ resolver: zodResolver(workspaceForm), defaultValues: { name: "" } });

  const submit = form.handleSubmit(async (input) => {
    try {
      const workspace = await create.mutateAsync(input);
      onDone();
      await navigate({ to: "/w/$slug", params: { slug: workspace.slug } });
    } catch {
      // Shown below from create.error.
    }
  });

  return (
    <form onSubmit={submit} className="grid gap-4">
      <DialogHeader>
        <DialogTitle>{t("common.workspace.new")}</DialogTitle>
        <DialogDescription>{t("common.workspace.createDescription")}</DialogDescription>
      </DialogHeader>
      <TextField
        label={t("common.workspace.name")}
        placeholder={t("common.workspace.namePlaceholder")}
        autoComplete="off"
        error={form.formState.errors.name?.message}
        {...form.register("name")}
      />
      <FormError error={create.error} />
      <DialogFooter>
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
  const form = useForm({
    resolver: zodResolver(projectForm),
    defaultValues: { name: "", key: "" },
  });

  const submit = form.handleSubmit(async (input) => {
    try {
      const project = await create.mutateAsync({ name: input.name, key: input.key || undefined });
      onDone();
      await navigate({
        to: "/w/$slug/p/$projectKey/board",
        params: { slug: workspace.slug, projectKey: project.key },
      });
    } catch {
      // Shown below from create.error.
    }
  });

  return (
    <form onSubmit={submit} className="grid gap-4">
      <DialogHeader>
        <DialogTitle>{t("common.project.new")}</DialogTitle>
        <DialogDescription>{t("common.project.createDescription")}</DialogDescription>
      </DialogHeader>
      <TextField
        label={t("common.project.name")}
        placeholder={t("common.project.namePlaceholder")}
        autoComplete="off"
        error={form.formState.errors.name?.message}
        {...form.register("name")}
      />
      <TextField
        label={t("common.project.key")}
        description={t("common.project.keyHint", { example: "WEB-12" })}
        autoComplete="off"
        spellCheck={false}
        error={form.formState.errors.key?.message}
        {...form.register("key")}
      />
      <FormError error={create.error} messages={{ exists: t("common.project.keyTaken") }} />
      <DialogFooter>
        <Button type="submit" pending={create.isPending}>
          {t("common.project.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}
