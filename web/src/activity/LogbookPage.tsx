import { useSearchParams } from "react-router";
import { HarborLogSubnav } from "../incidents/IncidentsPage";
import { PageShell } from "../ui/PageShell";
import { usePageTitle } from "../usePageTitle";
import { ExportLogbook } from "./ExportLogbook";
import { filtersToQuery, queryToFilters } from "./feedState";
import { LogbookTimeline } from "./LogbookTimeline";

export default function LogbookPage() {
  usePageTitle("Logbook");
  const [params, setParams] = useSearchParams();
  const filters = queryToFilters(params);
  return (
    <PageShell title="Logbook" maxWidth="max-w-4xl" actions={<ExportLogbook filters={filters} />}>
      <HarborLogSubnav active="logbook" />
      <LogbookTimeline
        filters={filters}
        onFiltersChange={(filters) => setParams(filtersToQuery(filters), { replace: true })}
      />
    </PageShell>
  );
}
