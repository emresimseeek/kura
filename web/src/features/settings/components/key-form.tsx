import { Link } from "@tanstack/react-router";
import { CircleCheck } from "lucide-react";
import { useEffect, useState } from "react";
import { useApiKeys, useCreateApiKey, useUpdateApiKey } from "@/api/account";
import type { ApiKey, ApiKeyScope, NewApiKey, Project } from "@/api/types";
import { TextField } from "@/components/text-field";
import { DialogBody } from "@/components/ui/dialog";
import { FieldLegend, FieldSet } from "@/components/ui/field";
import { RadioGroup } from "@/components/ui/radio-group";
import { getLocale, t } from "@/i18n";
import { formatDay, toDay } from "@/lib/format";
import {
  CheckRow,
  CopyBlock,
  CopyField,
  DoneFooter,
  Form,
  Modal,
  RadioRow,
  SelectField,
} from "./form";
import {
  type KeyOwner,
  OwnerName,
  origin,
  ScopeBadges,
  useAllProjects,
  useKeyOwners,
} from "./key-parts";

const scopeNames: ApiKeyScope[] = ["read", "write", "delete"];
const expiryDays = [7, 30, 90, 365];
const inDays = (days: string) => Date.now() + Number(days) * 86_400_000;

const toggle = <T,>(list: T[], item: T, on: boolean) =>
  on ? [...list, item] : list.filter((other) => other !== item);

/** The choices for the end of a key. */
const expiryOptions = () => [
  ...expiryDays.map((value) => ({
    value: String(value),
    label: t("settings.keys.days", { count: value }),
  })),
  { value: "", label: t("settings.keys.noExpiry") },
];

interface Places {
  /** Every project, also those made later. */
  all: boolean;
  chosen: string[];
}

function ProjectsField({
  projects,
  value: { all, chosen },
  onChange,
}: {
  projects: Project[];
  value: Places;
  onChange: (places: Places) => void;
}) {
  return (
    <FieldSet className="gap-2">
      <FieldLegend variant="label">{t("settings.keys.projects")}</FieldLegend>
      <RadioGroup
        aria-label={t("settings.keys.projects")}
        value={all ? "all" : "chosen"}
        onValueChange={(next) => onChange({ all: next === "all", chosen })}
      >
        <RadioRow
          value="all"
          label={t("settings.keys.allProjects")}
          description={t("settings.keys.allProjectsHint")}
        />
        <RadioRow
          value="chosen"
          label={t("settings.members.limit")}
          description={!all && chosen.length === 0 ? t("settings.keys.chooseProject") : undefined}
          disabled={projects.length === 0}
        />
      </RadioGroup>
      {!all && (
        <div className="ml-6 grid max-h-40 gap-2 overflow-y-auto overscroll-contain">
          {projects.map((project) => (
            <CheckRow
              key={project.id}
              label={`${project.name} (${project.key})`}
              checked={chosen.includes(project.id)}
              onChange={(on) => onChange({ all, chosen: toggle(chosen, project.id, on) })}
            />
          ))}
        </div>
      )}
    </FieldSet>
  );
}

/** Only for the key of an agent. A person stays that person in every program. */
function OwnNamesRow(props: { checked: boolean; onChange: (on: boolean) => void }) {
  return <CheckRow label={t("keys.ownNames")} description={t("keys.ownNamesHint")} {...props} />;
}

/** Makes a key, then shows it once with what a program needs to use it. */
export function NewKeyDialog({
  open,
  owners,
  ownerId,
  onClose,
}: {
  open: boolean;
  /** Whom it can be made for. */
  owners: KeyOwner[];
  /** Whom it is most likely for. */
  ownerId?: string;
  onClose: () => void;
}) {
  const [made, setMade] = useState<NewApiKey | null>(null);
  const close = () => {
    onClose();
    setMade(null);
  };
  return (
    <Modal
      open={open}
      onOpenChange={close}
      stays={made !== null}
      title={made ? t("keys.readyTitle", { name: made.name }) : t("settings.keys.create")}
      className={made ? "sm:max-w-2xl" : undefined}
    >
      {made ? (
        <Connect made={made} onDone={close} />
      ) : (
        <NewKey owners={owners} ownerId={ownerId} onMade={setMade} />
      )}
    </Modal>
  );
}

function NewKey({
  owners,
  ownerId,
  onMade,
}: {
  owners: KeyOwner[];
  ownerId?: string;
  onMade: (made: NewApiKey) => void;
}) {
  const projects = useAllProjects();
  const create = useCreateApiKey();
  const [owner, setOwner] = useState(ownerId ?? owners[0]?.id ?? "");
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<ApiKeyScope[]>(["read", "write"]);
  const [places, setPlaces] = useState<Places>({ all: true, chosen: [] });
  const [ownNames, setOwnNames] = useState(true);
  const [days, setDays] = useState("90");
  const forAgent = owners.find((item) => item.id === owner)?.kind === "agent";

  return (
    <Form
      onSubmit={async () =>
        onMade(
          await create.mutateAsync({
            user_id: owner,
            name,
            scopes,
            // None means all, also those made later.
            project_ids: places.all ? [] : places.chosen,
            ...(forAgent && { own_names: ownNames }),
            expires_at: days ? inDays(days) : undefined,
          }),
        )
      }
      submitLabel={t("settings.keys.create")}
      pending={create.isPending}
      error={create.error}
      disabled={!places.all && places.chosen.length === 0}
    >
      <p className="text-muted-foreground">
        {t("settings.keys.formHint")}{" "}
        <Link
          to="/settings/connect"
          className="rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {t("settings.keys.connectLink")}
        </Link>
      </p>
      {owners.length > 1 && (
        <SelectField
          label={t("keys.for")}
          value={owner}
          onChange={setOwner}
          options={owners.map((item) => ({ value: item.id, label: <OwnerName owner={item} /> }))}
        />
      )}
      <TextField
        label={t("settings.name")}
        required
        autoComplete="off"
        maxLength={60}
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <FieldSet className="gap-2">
        <FieldLegend variant="label">{t("settings.keys.scopes")}</FieldLegend>
        {scopeNames.map((scope) => (
          <CheckRow
            key={scope}
            label={t(`settings.keys.scope.${scope}`)}
            checked={scopes.includes(scope)}
            // Every key can read.
            disabled={scope === "read"}
            onChange={(on) => setScopes(toggle(scopes, scope, on))}
          />
        ))}
      </FieldSet>
      <ProjectsField projects={projects} value={places} onChange={setPlaces} />
      {forAgent && <OwnNamesRow checked={ownNames} onChange={setOwnNames} />}
      <SelectField
        label={t("settings.keys.expiry")}
        value={days}
        onChange={setDays}
        options={expiryOptions()}
      />
    </Form>
  );
}

/** The key, once, and what to put where so that a program can use it. */
function Connect({ made, onDone }: { made: NewApiKey; onDone: () => void }) {
  const server = window.location.origin;
  const config = {
    mcpServers: {
      kura: {
        type: "http",
        url: `${server}/mcp`,
        headers: { Authorization: `Bearer ${made.token}` },
      },
    },
  };
  return (
    <>
      <DialogBody>
        <CopyField label={t("settings.keys.token")} value={made.token} once />
        <CopyBlock
          label={t("keys.config")}
          description={t("keys.configHint")}
          value={JSON.stringify(config, null, 2)}
        />
        <CopyBlock
          label={t("keys.command")}
          description={t("keys.commandHint")}
          value={`curl -H "Authorization: Bearer ${made.token}" ${server}/api/v1/me`}
        />
      </DialogBody>
      <Connection keyId={made.id} />
      <DoneFooter onDone={onDone} />
    </>
  );
}

const lookAgain = 2_000;

/** Whether a program has used the key yet. It looks again while it is on screen. */
function Connection({ keyId }: { keyId: string }) {
  const key = useApiKeys(lookAgain).data?.find((item) => item.id === keyId);
  const used = key?.last_used_at ?? null;
  return (
    <div className="flex min-h-13 shrink-0 items-center gap-3 rounded-lg border px-3 py-2">
      {used === null ? (
        <span aria-hidden="true" className="grid size-4 shrink-0 place-items-center">
          <span className="size-2 animate-pulse rounded-full bg-muted-foreground motion-reduce:animate-none" />
        </span>
      ) : (
        <CircleCheck aria-hidden="true" className="size-4 shrink-0 text-(--tag-green)" />
      )}
      <div className="min-w-0">
        <p className="font-medium">
          {/* Said once, not with every second. */}
          <span role="status" className="sr-only">
            {t(used === null ? "keys.waiting" : "keys.connected")}
          </span>
          <span aria-hidden="true">
            {used === null ? t("keys.waiting") : <WorksSince time={used} />}
          </span>
        </p>
        <p className="truncate text-muted-foreground text-xs">
          {used === null
            ? t("keys.waitingHint")
            : origin(key?.last_used_client ?? "", key?.last_used_ip ?? "")}
        </p>
      </div>
    </div>
  );
}

/** "Connected, 5 seconds ago", counting. */
function WorksSince({ time }: { time: number }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1_000);
    return () => clearInterval(timer);
  }, []);
  const seconds = Math.max(0, Math.round((now - time) / 1000));
  const format = new Intl.RelativeTimeFormat(getLocale(), { numeric: "auto" });
  const ago =
    seconds < 60
      ? format.format(-seconds, "second")
      : format.format(-Math.trunc(seconds / 60), "minute");
  return <span className="tabular-nums">{t("keys.works", { time: ago })}</span>;
}

export function EditKeyDialog({ apiKey, onClose }: { apiKey: ApiKey | null; onClose: () => void }) {
  return (
    <Modal
      open={apiKey !== null}
      onOpenChange={onClose}
      title={t("keys.editItem", { name: apiKey?.name ?? "" })}
    >
      {apiKey && <EditKey apiKey={apiKey} onDone={onClose} />}
    </Modal>
  );
}

/** The end stays as it is until another one is chosen. */
const asItIs = "keep";

/** Name, projects and end of a key. Only what was changed is sent. */
function EditKey({ apiKey, onDone }: { apiKey: ApiKey; onDone: () => void }) {
  const projects = useAllProjects();
  const update = useUpdateApiKey();
  const [name, setName] = useState(apiKey.name);
  const [places, setPlaces] = useState<Places>({
    all: !apiKey.limited,
    chosen: apiKey.project_ids,
  });
  const [ownNames, setOwnNames] = useState(apiKey.own_names);
  const [days, setDays] = useState(apiKey.expires_at === null ? "" : asItIs);
  const owner = useKeyOwners().find((item) => item.id === apiKey.user_id);

  const samePlaces =
    places.all === !apiKey.limited &&
    [...places.chosen].sort().join() === [...apiKey.project_ids].sort().join();
  const sameEnd = days === (apiKey.expires_at === null ? "" : asItIs);

  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({
          id: apiKey.id,
          ...(name !== apiKey.name && { name }),
          ...(!samePlaces && (places.all ? { limited: false } : { project_ids: places.chosen })),
          ...(ownNames !== apiKey.own_names && { own_names: ownNames }),
          ...(!sameEnd && { expires_at: days ? inDays(days) : 0 }),
        });
        onDone();
      }}
      submitLabel={t("keys.save")}
      pending={update.isPending}
      error={update.error}
      disabled={!places.all && places.chosen.length === 0 && !samePlaces}
    >
      <TextField
        label={t("settings.name")}
        required
        autoComplete="off"
        maxLength={60}
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <div className="grid gap-2">
        <p className="font-medium">{t("keys.access")}</p>
        <ScopeBadges scopes={apiKey.scopes} />
        <p className="text-muted-foreground">{t("keys.scopesStay")}</p>
      </div>
      <ProjectsField projects={projects} value={places} onChange={setPlaces} />
      {owner?.kind === "agent" && apiKey.kind !== "browser" && (
        <OwnNamesRow checked={ownNames} onChange={setOwnNames} />
      )}
      <SelectField
        label={t("settings.keys.expiry")}
        value={days}
        onChange={setDays}
        options={[
          ...(apiKey.expires_at === null
            ? []
            : [
                {
                  value: asItIs,
                  label: t("keys.keepExpiry", {
                    date: formatDay(toDay(new Date(apiKey.expires_at))),
                  }),
                },
              ]),
          ...expiryOptions(),
        ]}
      />
    </Form>
  );
}
