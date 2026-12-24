import { useSearchParams } from "react-router";
import { Segmented } from "../ui/Segmented";
import { ChargesView } from "./AdminCharges";
import { InvoicesView } from "./AdminInvoices";

type PaymentsList = "invoices" | "charges";

/** The Payments tab shows one list at a time: the invoices, or the charges. */
export function PaymentsTab({ brand }: { brand: string }) {
  const [params, setParams] = useSearchParams();
  const list: PaymentsList = params.get("list") === "charges" ? "charges" : "invoices";
  const listSwitch = (
    <Segmented<PaymentsList>
      label="Payments list"
      brand={brand}
      value={list}
      // Each list has its own search, view and sort, so a switch starts from a plain address.
      onChange={(next) => setParams(next === "charges" ? { tab: "payments", list: next } : { tab: "payments" })}
      options={[
        { value: "invoices", label: "Invoices" },
        { value: "charges", label: "Charges" },
      ]}
    />
  );
  return list === "charges" ? (
    <ChargesView brand={brand} listSwitch={listSwitch} />
  ) : (
    <InvoicesView brand={brand} listSwitch={listSwitch} />
  );
}
