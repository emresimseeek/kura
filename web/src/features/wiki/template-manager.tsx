import { Placeholder } from "@/components/placeholder";

interface TemplateManagerProps {
  workspaceId: string;
  /** Leave it out for the templates of the whole workspace. */
  projectId?: string;
}

/** Lists, creates, edits and deletes page templates. */
export function TemplateManager(_props: TemplateManagerProps) {
  return <Placeholder />;
}
