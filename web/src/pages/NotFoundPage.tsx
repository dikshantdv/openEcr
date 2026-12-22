import { useNavigate } from "react-router-dom";
import { EmptyState } from "../components/Bits";
import { Page } from "../components/PageHeader";

export default function NotFoundPage() {
  const navigate = useNavigate();
  return (
    <Page>
      <EmptyState title="Nothing here" body="This page doesn't exist, or you don't have access to it." action={<button className="btn-sharp btn-secondary" onClick={() => navigate("/")}>Back to overview</button>} />
    </Page>
  );
}
