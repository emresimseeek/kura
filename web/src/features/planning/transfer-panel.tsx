import { Download } from "lucide-react";
import { useId, useState } from "react";
import { apiUrl } from "@/api/client";
import { useInstance } from "@/api/instance";
import { useImport } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type { ImportResult, Project } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { ErrorState, FormError } from "@/components/error-state";
import { FormSkeleton } from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatBytes } from "@/lib/format";
import { Choice } from "./choice";
import { canWrite } from "./writable";

interface TransferPanelProps {
  workspaceId: string;
  /** The project chosen at first. */
  projectId?: string;
}

const formats = ["json", "csv", "markdown"] as const;

/** Imports and exports projects. */
export function TransferPanel({ workspaceId, projectId }: TransferPanelProps) {
  const projects = useProjects(workspaceId, { archived: true });
  if (projects.isPending) return <FormSkeleton />;
  if (projects.isError) {
    return <ErrorState error={projects.error} onRetry={() => void projects.refetch()} />;
  }
  return (
    <div className="grid max-w-lg gap-8">
      <Export projects={projects.data} initial={projectId} />
      <Import workspaceId={workspaceId} projects={projects.data} initial={projectId} />
    </div>
  );
}

function Export({ projects, initial }: { projects: Project[]; initial?: string }) {
  const [chosen, setChosen] = useState(initial);
  const project = projects.find((item) => item.id === chosen) ?? projects[0];
  return (
    <section className="grid gap-3">
      <h2 className="font-medium">{t("planning.transfer.export")}</h2>
      {!project && <p className="text-muted-foreground">{t("planning.transfer.noProjects")}</p>}
      {project && (
        <>
          <Choice
            label={t("planning.project")}
            value={project.id}
            onChange={setChosen}
            options={projects.map((item) => ({ value: item.id, label: item.name }))}
            className="w-full"
          />
          <div className="flex flex-wrap gap-2">
            {formats.map((format) => (
              <Button key={format} variant="outline" asChild>
                <a href={apiUrl(`/projects/${project.id}/export`, { format })} download>
                  <Download aria-hidden="true" />
                  {t(`planning.transfer.${format}`)}
                </a>
              </Button>
            ))}
          </div>
        </>
      )}
    </section>
  );
}

function Import({
  workspaceId,
  projects,
  initial,
}: {
  workspaceId: string;
  projects: Project[];
  initial?: string;
}) {
  const fileId = useId();
  const maxBytes = useInstance().data?.max_upload_bytes ?? Number.POSITIVE_INFINITY;
  const workspaces = useWorkspaces();
  const upload = useImport(workspaceId);
  const [file, setFile] = useState<File | null>(null);
  const [chosen, setChosen] = useState(initial);
  const [key, setKey] = useState("");

  const writable = projects.filter(canWrite);
  const target = writable.find((item) => item.id === chosen) ?? writable[0];
  const csv = file?.name.toLowerCase().endsWith(".csv") ?? false;
  const viewer = workspaces.data?.find((item) => item.id === workspaceId)?.role === "viewer";
  const tooLarge = file !== null && file.size > maxBytes;
  const allowed = csv ? target !== undefined : !viewer;

  return (
    <form
      className="grid gap-3"
      onSubmit={(event) => {
        event.preventDefault();
        if (!file) return;
        const fields: Record<string, string> = {};
        if (csv && target) fields.project_id = target.id;
        if (!csv && key.trim()) fields.key = key.trim();
        upload.mutate({ file, fields });
      }}
    >
      <h2 className="font-medium">{t("planning.transfer.import")}</h2>
      <TextField
        id={fileId}
        type="file"
        accept=".json,.csv"
        label={t("planning.transfer.file")}
        description={t("planning.transfer.fileHint", {
          size: Number.isFinite(maxBytes) ? formatBytes(maxBytes) : "–",
        })}
        error={tooLarge ? t("planning.transfer.tooLarge") : undefined}
        onChange={(event) => {
          setFile(event.target.files?.[0] ?? null);
          upload.reset();
        }}
      />
      {file && csv && target && (
        <Choice
          label={t("planning.transfer.into")}
          value={target.id}
          onChange={setChosen}
          options={writable.map((item) => ({ value: item.id, label: item.name }))}
          className="w-full"
        />
      )}
      {file && !csv && (
        <TextField
          label={t("planning.transfer.key")}
          description={t("planning.transfer.keyHint")}
          value={key}
          maxLength={10}
          onChange={(event) => setKey(event.target.value.toUpperCase())}
        />
      )}
      {file && !allowed && (
        <p role="alert" className="text-destructive">
          {t("common.error.forbidden")}
        </p>
      )}
      <FormError error={upload.error} />
      <Button
        type="submit"
        className="justify-self-start"
        pending={upload.isPending}
        disabled={!file || tooLarge || !allowed}
      >
        {t("planning.transfer.submit")}
      </Button>
      <div aria-live="polite">{upload.data && <Result result={upload.data} />}</div>
    </form>
  );
}

function Result({ result }: { result: ImportResult }) {
  return (
    <div className="grid gap-2">
      <p>{t("planning.transfer.created", { count: result.created })}</p>
      {result.failed.length > 0 && (
        <>
          <p className="font-medium">
            {t("planning.transfer.failed", { count: result.failed.length })}
          </p>
          <ul className="max-h-60 overflow-auto text-muted-foreground">
            {result.failed.map((failure, index) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: failures have no identity
              <li key={index}>
                {failure.row !== undefined &&
                  `${t("planning.transfer.row", { row: failure.row })}: `}
                {failure.detail}
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
