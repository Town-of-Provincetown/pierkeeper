import { useSearchParams } from "react-router";
import { HarborLogSubnav } from "../incidents/IncidentsPage";
import { PageShell } from "../ui/PageShell";
import { usePageTitle } from "../usePageTitle";
import { filtersToQuery, queryToFilters } from "./feedState";
import { LogbookTimeline } from "./LogbookTimeline";

export default function LogbookPage() {
  usePageTitle("Logbook");
  const [params, setParams] = useSearchParams();
  return (
    <PageShell title="Logbook" maxWidth="max-w-4xl">
      <HarborLogSubnav active="logbook" />
      <LogbookTimeline
        filters={queryToFilters(params)}
        onFiltersChange={(filters) => setParams(filtersToQuery(filters), { replace: true })}
      />
    </PageShell>
  );
}
