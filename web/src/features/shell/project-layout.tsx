import { Outlet, useParams } from "@tanstack/react-router";
import { ProjectScope } from "./scope";

export default function ProjectLayout() {
  const { projectKey } = useParams({ strict: false });
  return (
    <ProjectScope>
      {/* Another project starts with fresh screens. */}
      <Outlet key={projectKey} />
    </ProjectScope>
  );
}
