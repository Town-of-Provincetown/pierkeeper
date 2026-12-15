import { useState } from "react";
import { useSearchParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { PageShell } from "../ui/PageShell";
import { HarborLogSubnav } from "../incidents/IncidentsPage";
import { StaffLogPanel } from "../incidents/StaffLogPanel";
import { Logbook } from "./Logbook";
import { filtersToQuery, queryToFilters } from "./feedState";

export default function LogbookPage() {
  usePageTitle("Logbook");
  const [params, setParams] = useSearchParams();
  const [feedRefresh, setFeedRefresh] = useState(0);
  return (
    <PageShell title="Logbook" subtitle="Everything that happens in the municipality, as it happens." maxWidth="max-w-5xl">
      <HarborLogSubnav active="logbook" />
      <StaffLogPanel onActivityChanged={() => setFeedRefresh((n) => n + 1)} />
      <Logbook
        heading={false}
        refreshKey={feedRefresh}
        filters={queryToFilters(params)}
        onFiltersChange={(filters) => setParams(filtersToQuery(filters), { replace: true })}
      />
    </PageShell>
  );
}
