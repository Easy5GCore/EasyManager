// The alert rows both the Alerts page and the Overview show: severity,
// product, node, since and a link to the product's own page.
import { Link } from "@tanstack/react-router";
import { ExternalLink } from "lucide-react";
import { SEVERITY_TONES, SEVERITY_WORDS, alertLink, alertNode, sinceWords, type AlertLike } from "@/lib/alerts";
import { fmtTime } from "@/lib/utils";
import { Badge, Table, Td, Th, Tip } from "@/components/ui";

/** AlertTable lists alerts, most serious first (the server's order). */
export function AlertTable({ items, now }: { items: AlertLike[]; now: number }) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>Severity</Th>
          <Th>Product</Th>
          <Th>Node</Th>
          <Th>Alert</Th>
          <Th>Since</Th>
          <Th className="text-right">Open</Th>
        </tr>
      </thead>
      <tbody>
        {items.map((x) => {
          const link = alertLink(x);
          return (
            <tr key={x.key} data-alert={x.key}>
              <Td>
                <Badge tone={SEVERITY_TONES[x.severity]}>{SEVERITY_WORDS[x.severity]}</Badge>
              </Td>
              <Td className="whitespace-nowrap">{x.product}</Td>
              <Td className="whitespace-nowrap text-fg-muted">{alertNode(x)}</Td>
              <Td className="max-w-xl text-[13px]">
                {x.text}
                <span className="ml-2 text-[11.5px] text-fg-subtle">{x.source === "core" ? "Raised by the core node" : x.source === "manager" ? "EasyManager" : "From the cluster view"}</span>
              </Td>
              <Td className="whitespace-nowrap text-fg-muted">
                <Tip content={fmtTime(x.since)}>
                  <span>{sinceWords(x.since, now)}</span>
                </Tip>
              </Td>
              <Td className="text-right whitespace-nowrap">
                {link &&
                  (link.external ? (
                    <a href={link.href} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-[12.5px] text-accent hover:underline">
                      {link.label} <ExternalLink className="size-3" aria-hidden />
                    </a>
                  ) : (
                    <Link to="/cluster" className="text-[12.5px] text-accent hover:underline">
                      {link.label}
                    </Link>
                  ))}
              </Td>
            </tr>
          );
        })}
      </tbody>
    </Table>
  );
}
