import { ChevronDown, CircleAlert } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useIssuesPreview, useTakeIssues } from "@/api/github-issues";
import type { GitIssueChoice, GitIssuePreview, ProjectRepo } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { Line, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Field, FieldLabel } from "@/components/ui/field";
import { RadioGroup } from "@/components/ui/radio-group";
import { OptionPicker } from "@/features/issues/picker";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatNumber, parseDay } from "@/lib/format";
import { CheckRow, Form, RadioRow } from "../components/form";
import { Facts } from "../components/layout";

const states = ["open", "all", "none"] as const;

/** Has a project take over the issues of a repository. Before that it says what will come. */
export function TakeIssuesForm({ repo, onDone }: { repo: ProjectRepo; onDone: () => void }) {
  const take = useTakeIssues(repo.project_id);
  const isPublic = useProject().visibility === "public";
  const [state, setState] = useState<GitIssueChoice["state"]>("open");
  const [labels, setLabels] = useState<string[]>([]);
  const [since, setSince] = useState<string | null>(null);
  const [made, setMade] = useState<string[]>([]);
  const past = state !== "none";
  const choice: GitIssueChoice = {
    state,
    ...(past && labels.length > 0 && { labels }),
    ...(past && since && { since: parseDay(since).getTime() }),
  };
  const preview = useIssuesPreview(repo.id, choice);
  // With a label chosen, the answer knows only the labels of those issues.
  const known = useIssuesPreview(repo.id, { state }).data?.labels ?? [];
  const found = preview.data;
  const missing = past ? (found?.labels ?? []).filter((label) => label.label_id === null) : [];
  const count = past ? (found?.issues ?? 0) : 0;

  return (
    <Form
      onSubmit={async () => {
        const make = missing.map(({ name }) => name).filter((name) => made.includes(name));
        await take.mutateAsync({
          id: repo.id,
          ...choice,
          ...(make.length > 0 && { make_labels: make }),
        });
        onDone();
      }}
      submitLabel={
        count > 0
          ? t("git.take.submit", { count })
          : t(past && !found ? "git.issues.take" : "git.take.followNew")
      }
      pending={take.isPending}
      error={take.error}
      // With nothing to take over and the new ones coming already, there is nothing to do.
      disabled={!found || (count === 0 && repo.follows_issues)}
    >
      <Field>
        <FieldLabel asChild>
          <span id="take-before">{t("git.take.before")}</span>
        </FieldLabel>
        <RadioGroup
          aria-labelledby="take-before"
          value={state}
          onValueChange={(next) => {
            setState(next as GitIssueChoice["state"]);
            take.reset();
          }}
        >
          {states.map((value) => (
            <RadioRow key={value} value={value} label={t(`git.take.${value}`)} />
          ))}
        </RadioGroup>
      </Field>
      {past && (
        <>
          <LabelsField
            value={labels}
            options={known.map(({ name }) => name)}
            onChange={setLabels}
            waiting={preview.isPending}
          />
          <Field>
            <FieldLabel asChild>
              <span aria-hidden="true">{t("git.take.since")}</span>
            </FieldLabel>
            <DatePicker
              label={t("git.take.since")}
              placeholder={t("git.take.anyTime")}
              value={since}
              onChange={setSince}
              className="w-full border-input"
            />
          </Field>
        </>
      )}
      <FormError error={preview.error} />
      {past && !preview.isError && <Found preview={found} open={!repo.private} />}
      {found && past && found.known > 0 && (
        <p className="text-muted-foreground">{t("git.take.known", { count: found.known })}</p>
      )}
      {found?.wider_readers && (
        <p role="status" className="flex items-start gap-1.5">
          <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
          {t(isPublic ? "git.take.widerPublic" : "git.take.wider")}
        </p>
      )}
      {missing.length > 0 && (
        <fieldset className="grid grid-cols-1 gap-2">
          <legend className="contents">
            <span className="font-medium">{t("git.take.missing")}</span>
          </legend>
          <p className="text-muted-foreground">{t("git.take.missingHint")}</p>
          {missing.map(({ name, issues }) => (
            <CheckRow
              key={name}
              label={
                <span className="flex min-w-0 items-center gap-2">
                  <span className="truncate">{name}</span>
                  <span className="text-muted-foreground tabular-nums">{formatNumber(issues)}</span>
                </span>
              }
              checked={made.includes(name)}
              onChange={(on) =>
                setMade((all) => (on ? [...all, name] : all.filter((item) => item !== name)))
              }
            />
          ))}
        </fieldset>
      )}
    </Form>
  );
}

function LabelsField({
  value,
  options,
  onChange,
  waiting,
}: {
  value: string[];
  options: string[];
  onChange: (labels: string[]) => void;
  waiting: boolean;
}) {
  const label = t("git.take.labels");
  const chosen = value.join(", ");
  return (
    <Field>
      <FieldLabel asChild>
        <span aria-hidden="true">{label}</span>
      </FieldLabel>
      <OptionPicker
        wide
        multiple
        label={label}
        // One that was chosen before stays in the list, also when no issue of the state has it.
        options={[...new Set([...options, ...value])].map((name) => ({ value: name, label: name }))}
        value={value}
        onChange={onChange}
        emptyText={t(waiting ? "common.loading" : "git.take.noLabels")}
        trigger={
          <Button
            type="button"
            variant="outline"
            className="w-full justify-between border-input font-normal"
            aria-label={`${label}: ${chosen || t("git.take.anyLabel")}`}
          >
            <span className="truncate">{chosen || t("git.take.anyLabel")}</span>
            <ChevronDown aria-hidden="true" className="text-muted-foreground" />
          </Button>
        }
      />
    </Field>
  );
}

/** What the choice would bring. The rows stand from the start, and only their numbers are missing. */
function Found({
  preview,
  open,
}: {
  preview: GitIssuePreview | undefined;
  /** On a public repository everybody can write issues. */
  open: boolean;
}) {
  const value = (of: (preview: GitIssuePreview) => { main: string; more?: ReactNode }) => {
    if (!preview) {
      return (
        <Waiting>
          <Line width={48} />
        </Waiting>
      );
    }
    const { main, more } = of(preview);
    return (
      <>
        {main}
        {more && <span className="block text-muted-foreground text-xs">{more}</span>}
      </>
    );
  };
  return (
    <Facts
      items={[
        [
          t("git.take.issues"),
          value(({ issues, open, closed }) => ({
            main: formatNumber(issues),
            more: closed > 0 && t("git.take.states", { open, closed }),
          })),
        ],
        [t("git.take.comments"), value(({ comments }) => ({ main: formatNumber(comments) }))],
        ...(open
          ? ([
              [
                t("git.take.outside"),
                value(({ outside }) => ({
                  main: formatNumber(outside),
                  more: outside > 0 && t("git.take.outsideHint"),
                })),
              ],
            ] as [string, ReactNode][])
          : []),
        [
          t("git.take.people"),
          value(({ people }) => {
            const here = people.filter((person) => person.user_id !== null);
            const count = people.length - here.length;
            const unknown = count > 0 && t("git.take.unknown", { count });
            return named(
              here.map(({ login }) => login),
              unknown,
            );
          }),
        ],
        [
          t("git.take.milestones"),
          value(({ milestones }) => {
            const here = milestones.filter((milestone) => milestone.release_id !== null);
            const count = milestones.length - here.length;
            const unmatched = count > 0 && t("git.take.unmatched", { count });
            return named(
              here.map(({ title }) => title),
              unmatched,
            );
          }),
        ],
      ]}
    />
  );
}

/** Those that are found here by name, and how many are not. */
function named(names: string[], others: string | false) {
  if (names.length > 0) return { main: names.join(", "), more: others };
  return { main: others || t("common.none") };
}
