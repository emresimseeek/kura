import { PenLine } from "lucide-react";
import { RadioGroup as RadioGroupPrimitive } from "radix-ui";
import { useState } from "react";
import { useCreateAgent, useRenameAgent } from "@/api/members";
import type { MemberUser } from "@/api/types";
import { agentPrograms, ProgramLogo } from "@/components/agent-programs";
import { TextField } from "@/components/text-field";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { Form, SelectField } from "./form";

const manualChoice = "manual";

/**
 * Picks the next free display name for an agent created from a known program:
 * "Claude Code", then "Claude Code 2", "Claude Code 3", ...
 */
export function nextAgentName(base: string, existingNames: string[]): string {
  const taken = new Set(existingNames.map((name) => name.trim().toLowerCase()));
  if (!taken.has(base.trim().toLowerCase())) return base;
  for (let n = 2; ; n++) {
    const candidate = `${base} ${n}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
}

const tileClass =
  "flex h-10 w-full cursor-pointer items-center gap-2.5 rounded-md border border-border bg-background px-3 text-left text-sm font-medium outline-none transition-colors hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring data-[state=checked]:border-ring data-[state=checked]:bg-muted/70";

/** Dialog body for creating an agent by picking its program, or entering a name manually. */
export function CreateAgentForm({
  existingNames,
  onDone,
}: {
  existingNames: string[];
  onDone: () => void;
}) {
  const workspace = useWorkspace();
  const create = useCreateAgent(workspace.id);
  const [choice, setChoice] = useState<string>(agentPrograms[0]?.id ?? manualChoice);
  const [manualName, setManualName] = useState("");
  const isManual = choice === manualChoice;

  return (
    <Form
      onSubmit={async () => {
        if (isManual) {
          await create.mutateAsync({ name: manualName });
        } else {
          const program = agentPrograms.find((item) => item.id === choice);
          const name = nextAgentName(program?.label ?? choice, existingNames);
          await create.mutateAsync({ name, program: choice });
        }
        onDone();
      }}
      submitLabel={t("settings.agents.create")}
      pending={create.isPending}
      error={create.error}
      disabled={isManual && !manualName.trim()}
    >
      <RadioGroupPrimitive.Root
        aria-label={t("settings.agents.program")}
        value={choice}
        onValueChange={setChoice}
        className="grid gap-3"
      >
        <div className="grid grid-cols-2 gap-2">
          {agentPrograms.map((program) => (
            <RadioGroupPrimitive.Item key={program.id} value={program.id} className={tileClass}>
              <ProgramLogo program={program.id} className="size-4" />
              <span className="truncate">{program.label}</span>
            </RadioGroupPrimitive.Item>
          ))}
        </div>
        <div className="border-t pt-3">
          <RadioGroupPrimitive.Item
            value={manualChoice}
            className={cn(tileClass, "text-muted-foreground data-[state=checked]:text-foreground")}
          >
            <PenLine aria-hidden="true" className="size-4 shrink-0" />
            <span className="truncate">{t("settings.agents.enterManually")}</span>
          </RadioGroupPrimitive.Item>
        </div>
      </RadioGroupPrimitive.Root>
      {isManual && (
        <TextField
          label={t("settings.name")}
          required
          maxLength={80}
          autoComplete="off"
          autoFocus
          value={manualName}
          onChange={(event) => setManualName(event.target.value)}
        />
      )}
    </Form>
  );
}

/** Dialog body for editing an existing agent's name and program. */
export function EditAgentForm({ agent, onDone }: { agent: MemberUser; onDone: () => void }) {
  const workspace = useWorkspace();
  const update = useRenameAgent(workspace.id);
  const [name, setName] = useState(agent.name);
  const [program, setProgram] = useState(agent.program ?? "");

  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({ id: agent.id, name, program });
        onDone();
      }}
      submitLabel={t("settings.save")}
      pending={update.isPending}
      error={update.error}
      disabled={!name.trim()}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={80}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <SelectField
        label={t("settings.agents.program")}
        value={program}
        onChange={setProgram}
        options={[
          { value: "", label: t("settings.agents.noProgram") },
          ...agentPrograms.map((item) => ({
            value: item.id,
            label: (
              <span className="flex min-w-0 items-center gap-2">
                <ProgramLogo program={item.id} className="size-4" />
                <span className="truncate">{item.label}</span>
              </span>
            ),
          })),
        ]}
      />
    </Form>
  );
}
