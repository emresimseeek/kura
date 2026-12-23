import { Navigate, useParams } from "@tanstack/react-router";

/** /new and /w/$slug/new: the form for a new issue, filled from the address. It creates nothing. */
export default function NewIssueLinkRoute() {
  const { slug } = useParams({ strict: false });
  if (!slug) return <Navigate to="/" replace />;
  return <Navigate to="/w/$slug" params={{ slug }} replace />;
}
