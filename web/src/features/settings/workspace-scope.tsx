import { Outlet, useParams } from "@tanstack/react-router";
import { WorkspaceScope } from "@/features/shell/scope";

export default function WorkspaceSettingsScope() {
  const { slug } = useParams({ strict: false });
  return (
    <WorkspaceScope>
      <Outlet key={slug} />
    </WorkspaceScope>
  );
}
