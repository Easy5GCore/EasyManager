import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { DatabaseBackup, Download, FileSearch, History, Rocket, RotateCcw, ScanSearch, Trash2, Upload } from "lucide-react";
import { api, appHeaders, errorMessage, unwrap, ApiError, type Schemas } from "@/lib/api";
import { socket } from "@/lib/ws";
import { fmtRelative, fmtTime } from "@/lib/utils";
import {
  RESTORE_WORD,
  backupStatusLabel,
  backupTone,
  canAdvance,
  defaultParts,
  fmtBytes,
  orderedParts,
  partName,
  partStatusLabel,
  partTone,
  partsSummary,
  passphraseProblem,
  restoreWarnings,
  scheduleProblem,
  scheduleWords,
  stepRows,
  weekdayName,
  type WizardStep,
} from "@/lib/backups";
import { Page } from "@/components/layout/AppShell";
import { SectionLayout } from "@/components/layout/SectionLayout";
import { useSection } from "@/components/layout/useSection";
import type { SectionItem } from "@/lib/sectionnav";
import { useJob } from "@/components/config/JobProgress";
import { MockRestore, type MockTarget } from "@/components/backups/MockRestore";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

type Entry = Schemas["ClusterBackupEntry"];
type Inspection = Schemas["ClusterBackupInspection"];
type Schedule = Schemas["ClusterBackupSchedule"];
type Parts = ("core" | "ims" | "dns" | "epdg-a" | "epdg-b")[];
type Tab = "backups" | "mock" | "schedule" | "deploy";

const BACKUPS = ["backups"] as const;
const SCHEDULE = ["backups", "schedule"] as const;

/** useBackupsLive refetches the list and the schedule when the server says they changed. */
function useBackupsLive() {
  const qc = useQueryClient();
  useEffect(() => socket.subscribe("backups", () => void qc.invalidateQueries({ queryKey: BACKUPS })), [qc]);
}

const BACKUP_SECTIONS: SectionItem<Tab>[] = [
  { id: "backups", label: "Backups" },
  { id: "mock", label: "Mock Restore" },
  { id: "schedule", label: "Schedule" },
  { id: "deploy", label: "Deploy From Backup" },
];

/** The Backups page: the unified cluster backup (design section 9). */
export function BackupsPage() {
  const [tab, setTab] = useSection("/backups", BACKUP_SECTIONS, "backups");
  useBackupsLive();
  return (
    <SectionLayout id="backups" title="Backups" sections={BACKUP_SECTIONS} current={tab} onSelect={setTab}>
    <Page>
      <PageHeader
        icon={<DatabaseBackup className="size-4.5" />}
        title="Backups"
        description="One encrypted file with everything: each product's own full backup (the packet core, EasyIMS, EasyDNS, both ePDG nodes) and EasyManager's own database, made through the owner tokens. It holds every key and subscriber of the cluster, so keep it safe and keep its passphrase apart from it."
      />
      {tab === "backups" && <BackupsTab />}
      {tab === "mock" && <MockTab />}
      {tab === "schedule" && <ScheduleTab />}
      {tab === "deploy" && <DeployTab />}
    </Page>
    </SectionLayout>
  );
}

/** uploadBackup sends a backup file to EasyManager's upload area and returns its upload id. */
async function uploadBackup(f: File): Promise<string> {
  const h = new Headers({ "Content-Type": "application/octet-stream" });
  appHeaders("POST", h);
  const r = await fetch("/api/v1/backups/upload", { method: "POST", headers: h, body: f, credentials: "same-origin" });
  if (!r.ok) {
    const p = await r.json().catch(() => ({}) as { detail?: string });
    throw new ApiError(r.status, p.detail ?? `Upload failed (${r.status})`);
  }
  return ((await r.json()) as { upload: string }).upload;
}

/* ---------- the list ---------- */

function BackupsTab() {
  const qc = useQueryClient();
  const list = useQuery({ queryKey: BACKUPS, queryFn: () => unwrap(api.GET("/backups")), refetchInterval: 5000 });
  const [job, setJob] = useState<number | undefined>();
  const [make, setMake] = useState(false);
  const [inspect, setInspect] = useState<{ id?: string; upload?: string; name: string } | undefined>();
  const [mock, setMock] = useState<MockTarget | undefined>();
  const [restore, setRestore] = useState<Entry | undefined>();
  const [del, setDel] = useState<Entry | undefined>();
  const fileRef = useRef<HTMLInputElement>(null);
  const [uploading, setUploading] = useState(false);

  const remove = useMutation({
    mutationFn: (e: Entry) => unwrap(api.DELETE("/backups/{id}", { params: { path: { id: e.id } } })),
    onSuccess: () => {
      toast.success("Backup deleted");
      setDel(undefined);
      void qc.invalidateQueries({ queryKey: BACKUPS });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  async function upload(f: File) {
    setUploading(true);
    try {
      setInspect({ upload: await uploadBackup(f), name: f.name });
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }

  const rows = list.data ?? [];
  return (
    <div className="space-y-4">
      {job !== undefined && <JobCard id={job} title="Backup in Progress" onDone={() => void qc.invalidateQueries({ queryKey: BACKUPS })} onClose={() => setJob(undefined)} />}
      <Card>
        <CardHeader
          title="Stored Backups"
          description={
            <>
              In /var/lib/easymanager/backups on this EasyManager, newest first. A partial backup says which product was left out and why.
            </>
          }
          actions={
            <>
              <input ref={fileRef} type="file" accept=".easycore-backup" hidden onChange={(e) => e.target.files?.[0] && void upload(e.target.files[0])} />
              <Button onClick={() => fileRef.current?.click()} loading={uploading}>
                <Upload className="size-4" />
                Upload and Inspect
              </Button>
              <Button variant="primary" onClick={() => setMake(true)}>
                <DatabaseBackup className="size-4" />
                Back Up Now
              </Button>
            </>
          }
        />
        <ErrorBox error={list.error} className="m-3" />
        {list.isLoading ? (
          <Spinner className="m-6" />
        ) : !rows.length ? (
          <Empty icon={<DatabaseBackup className="size-6" />} title="No Backups Yet">
            Press Back Up Now to make the first one, or upload a file made elsewhere. To compare a backup with the cluster without restoring it, open Mock Restore above.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Backup</Th>
                <Th>Status</Th>
                <Th>Parts</Th>
                <Th className="text-right">Size</Th>
                <Th className="text-right">Actions</Th>
              </tr>
            </thead>
            <tbody>
              {rows.map((e) => (
                <tr key={e.id}>
                  <Td>
                    <div className="font-medium text-fg">{e.cluster}</div>
                    <div className="text-xs text-fg-muted" title={fmtTime(e.created_at)}>
                      Created: {fmtRelative(e.created_at)}, By: {e.created_by || "System"}, Trigger: {e.trigger}, Encryption: {e.encryption === "age-key" ? "Age Key" : "Passphrase"}
                    </div>
                    <div className="mono text-[11px] text-fg-subtle">{e.file}</div>
                  </Td>
                  <Td>
                    <Badge tone={backupTone(e.status)}>{backupStatusLabel(e.status)}</Badge>
                  </Td>
                  <Td className="text-xs text-fg-muted">{partsSummary(e.parts)}</Td>
                  <Td className="text-right text-xs">{fmtBytes(e.size)}</Td>
                  <Td className="text-right">
                    <div className="flex flex-wrap justify-end gap-1.5">
                      <Button size="sm" onClick={() => setInspect({ id: e.id, name: e.file })}>
                        <FileSearch className="size-3.5" />
                        Inspect
                      </Button>
                      <Button size="sm" onClick={() => setMock({ id: e.id, name: e.file })}>
                        <ScanSearch className="size-3.5" />
                        Mock Restore
                      </Button>
                      <Button size="sm" onClick={() => setRestore(e)}>
                        <RotateCcw className="size-3.5" />
                        Restore
                      </Button>
                      <a href={`/api/v1/backups/${encodeURIComponent(e.id)}/download`} download={e.file}>
                        <Button size="sm" type="button">
                          <Download className="size-3.5" />
                          Download
                        </Button>
                      </a>
                      <Button size="sm" variant="danger" onClick={() => setDel(e)}>
                        <Trash2 className="size-3.5" />
                        Delete
                      </Button>
                    </div>
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      <MakeDialog
        open={make}
        onClose={() => setMake(false)}
        onStarted={(id) => {
          setMake(false);
          setJob(id);
        }}
      />
      {inspect && <InspectDialog target={inspect} onClose={() => setInspect(undefined)} onMock={(t) => { setInspect(undefined); setMock(t); }} />}
      {mock && <MockRestore target={mock} onClose={() => setMock(undefined)} renderJob={(id) => <JobCard id={id} title="Comparing the Backup" />} />}
      {restore && <RestoreWizard entry={restore} onClose={() => setRestore(undefined)} />}
      <Confirm
        open={!!del}
        onOpenChange={(v) => !v && setDel(undefined)}
        title="Delete This Backup?"
        confirmLabel="Delete"
        danger
        loading={remove.isPending}
        onConfirm={() => del && remove.mutate(del)}
      >
        {del?.file} is deleted from this EasyManager. A copy you downloaded stays where you put it.
      </Confirm>
    </div>
  );
}

/** JobCard shows a backup or restore job's steps, one row per part, live. */
function JobCard({ id, title, onDone, onClose }: { id: number; title: string; onDone?: () => void; onClose?: () => void }) {
  const q = useJob(id);
  const j = q.data;
  const rows = stepRows(j?.steps);
  const finished = !!j?.finished_at;
  const fired = useRef(false);
  useEffect(() => {
    if (finished && !fired.current) {
      fired.current = true;
      onDone?.();
    }
  }, [finished, onDone]);
  const tone = !j ? "info" : j.status === "succeeded" ? (rows.some((r) => r.tone !== "ok") ? "warn" : "ok") : j.status === "failed" || j.status === "partial" ? "err" : "info";
  return (
    <Card>
      <CardHeader
        title={title}
        description={j ? `Job ${j.id}: ${j.title}` : "Starting..."}
        actions={
          <>
            <Badge tone={tone}>{!j ? "Starting" : finished ? (j.status === "succeeded" ? (tone === "warn" ? "Finished, Partial" : "Finished") : "Failed") : "Running"}</Badge>
            <Link to="/jobs/$id" params={{ id: String(id) }}>
              <Button size="sm">
                <History className="size-3.5" />
                Job Log
              </Button>
            </Link>
            {finished && onClose && (
              <Button size="sm" onClick={onClose}>
                Dismiss
              </Button>
            )}
          </>
        }
      />
      <div className="divide-y divide-line">
        {rows.map((r) => (
          <div key={r.seq} className="flex items-start justify-between gap-3 px-4 py-2">
            <div className="min-w-0">
              <div className="text-sm text-fg">{r.name}</div>
              {r.note && <div className={`mono mt-0.5 text-xs ${r.tone === "err" ? "text-err" : "text-fg-muted"}`}>{r.note}</div>}
            </div>
            <Badge tone={r.tone}>{r.state}</Badge>
          </div>
        ))}
      </div>
      {j?.error && <ErrorBox error={new Error(j.error)} className="m-3" />}
    </Card>
  );
}

/* ---------- mock restore ---------- */

type MockSource = "stored" | "upload";

/** MockTab compares a stored or uploaded backup with the cluster as it is now; nothing is restored. */
function MockTab() {
  const list = useQuery({ queryKey: BACKUPS, queryFn: () => unwrap(api.GET("/backups")) });
  const rows = useMemo(() => list.data ?? [], [list.data]);
  const [source, setSource] = useState<MockSource>("stored");
  const [picked, setPicked] = useState("");
  const [file, setFile] = useState<{ upload: string; name: string } | undefined>();
  const [uploading, setUploading] = useState(false);
  const [mock, setMock] = useState<MockTarget | undefined>();
  const fileRef = useRef<HTMLInputElement>(null);

  // With no stored backup the upload is the only source.
  const src: MockSource = rows.length ? source : "upload";
  const entry = rows.find((e) => e.id === picked) ?? rows[0];
  const target: MockTarget | undefined = src === "stored" ? (entry ? { id: entry.id, name: entry.file } : undefined) : file;

  async function pick(f: File) {
    setUploading(true);
    try {
      setFile({ upload: await uploadBackup(f), name: f.name });
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Mock Restore"
          description="Compares a backup with the cluster as it is now. For each product it lists every configuration file, database table and secret the backup would put back, and opens a side-by-side diff of any of them: Now on the left, Backup on the right. Nothing is restored, and closing the comparison discards it."
        />
        <div className="space-y-4 p-4">
          {list.isLoading ? (
            <Spinner />
          ) : (
            <>
              <ErrorBox error={list.error} />
              <Field label="Backup">
                <div>
                  <Segmented<MockSource>
                    value={src}
                    onChange={setSource}
                    options={[
                      { value: "stored", label: `Stored Backup (${rows.length})`, disabled: !rows.length },
                      { value: "upload", label: "Upload a File" },
                    ]}
                  />
                </div>
              </Field>
              {src === "stored" && entry && (
                <Field label="Stored Backup" hint={`Created: ${fmtTime(entry.created_at)}, Parts: ${partsSummary(entry.parts)}, Size: ${fmtBytes(entry.size)}`}>
                  <Select value={entry.id} onChange={(e) => setPicked(e.target.value)}>
                    {rows.map((e) => (
                      <option key={e.id} value={e.id}>
                        {e.file}
                      </option>
                    ))}
                  </Select>
                </Field>
              )}
              {src === "upload" && (
                <Field label="Backup File" hint={rows.length ? "An .easycore-backup file, from this EasyManager or another one." : "No backups are stored on this EasyManager: upload an .easycore-backup file."}>
                  <div className="flex items-center gap-3">
                    <input ref={fileRef} type="file" accept=".easycore-backup" hidden onChange={(e) => e.target.files?.[0] && void pick(e.target.files[0])} />
                    <Button onClick={() => fileRef.current?.click()} loading={uploading}>
                      <Upload className="size-4" />
                      {file ? "Choose Another File" : "Choose File"}
                    </Button>
                    <span className="mono truncate text-xs text-fg-muted">{file ? `Uploaded: ${file.name}` : "No File Chosen"}</span>
                  </div>
                </Field>
              )}
              <div className="flex justify-end">
                <Button variant="primary" disabled={!target || uploading} onClick={() => target && setMock(target)}>
                  <ScanSearch className="size-4" />
                  Mock Restore
                </Button>
              </div>
            </>
          )}
        </div>
      </Card>
      {mock && <MockRestore target={mock} onClose={() => setMock(undefined)} renderJob={(id) => <JobCard id={id} title="Comparing the Backup" />} />}
    </div>
  );
}

/* ---------- back up now ---------- */

function MakeDialog({ open, onClose, onStarted }: { open: boolean; onClose: () => void; onStarted: (job: number) => void }) {
  const [pass, setPass] = useState("");
  const [confirm, setConfirm] = useState("");
  const problem = passphraseProblem(pass, confirm);
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/backups", { body: { passphrase: pass } })),
    onSuccess: (r) => {
      setPass("");
      setConfirm("");
      onStarted(r.job_id);
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => !v && onClose()}
      title="Back Up the Whole Cluster"
      description="Each product makes its own encrypted backup; EasyManager seals them into one file with this passphrase."
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!!problem} loading={start.isPending} onClick={() => start.mutate()}>
            Back Up Now
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Callout tone="warn" title="Keep the Passphrase">
          It is not stored anywhere. Without it the backup cannot be opened, and nobody can recover it for you.
        </Callout>
        <Field label="Passphrase" hint="At least 12 characters.">
          <Input type="password" autoComplete="new-password" value={pass} onChange={(e) => setPass(e.target.value)} />
        </Field>
        <Field label="Confirm Passphrase" error={confirm && problem && pass.length >= 12 ? problem : undefined}>
          <Input type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
      </div>
    </Dialog>
  );
}

/* ---------- inspect ---------- */

function useInspect(target: { id?: string; upload?: string }) {
  return useMutation({
    mutationFn: (passphrase: string) => unwrap(api.POST("/backups/inspect", { body: { id: target.id, upload: target.upload, passphrase } })),
  });
}

function InspectDialog({ target, onClose, onMock }: { target: { id?: string; upload?: string; name: string }; onClose: () => void; onMock: (t: MockTarget) => void }) {
  const qc = useQueryClient();
  const [pass, setPass] = useState("");
  const insp = useInspect(target);
  const imp = useMutation({
    mutationFn: () => unwrap(api.POST("/backups/import", { body: { upload: target.upload!, passphrase: pass } })),
    onSuccess: () => {
      toast.success("Backup added to the stored backups");
      void qc.invalidateQueries({ queryKey: BACKUPS });
      onClose();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title={`Inspect: ${target.name}`}
      description="Opens the file, checks every part's checksum and shows what it holds. Nothing changes."
      footer={
        <>
          {target.upload && insp.data && (
            <Button onClick={() => onMock({ upload: target.upload, name: target.name })}>
              <ScanSearch className="size-4" />
              Mock Restore
            </Button>
          )}
          {target.upload && insp.data && (
            <Button variant="primary" loading={imp.isPending} onClick={() => imp.mutate()}>
              Add to Stored Backups
            </Button>
          )}
          <Button onClick={onClose}>Close</Button>
        </>
      }
    >
      <form
        className="mb-4 flex items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (pass) insp.mutate(pass);
        }}
      >
        <div className="min-w-0 flex-1">
          <Field label="Passphrase or Age Private Key" hint="A scheduled backup opens with the private key of the public key it was made to.">
            <Input type="password" autoComplete="off" value={pass} onChange={(e) => setPass(e.target.value)} />
          </Field>
        </div>
        <Button type="submit" variant="primary" loading={insp.isPending} disabled={!pass}>
          Open and Check
        </Button>
      </form>
      <ErrorBox error={insp.error} className="mb-3" />
      {insp.data && <InspectionView insp={insp.data} />}
    </Dialog>
  );
}

function InspectionView({ insp }: { insp: Inspection }) {
  const m = insp.manifest;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <Badge tone="ok">Checksums Verified</Badge>
        <Badge tone={m.partial ? "warn" : "ok"}>{m.partial ? "Partial" : "Complete"}</Badge>
        <span className="text-fg-muted">
          Cluster: {m.cluster}, Created: {fmtTime(m.created_at)}, EasyManager: {m.easymanager_version}, File Format: {m.format_version}
        </span>
      </div>
      <Table>
        <thead>
          <tr>
            <Th>Part</Th>
            <Th>Node</Th>
            <Th>Status</Th>
            <Th>Product Version</Th>
            <Th className="text-right">Size</Th>
            <Th>SHA-256</Th>
          </tr>
        </thead>
        <tbody>
          {m.parts.map((p) => (
            <tr key={p.kind}>
              <Td>
                {partName(p.kind)}
                {p.error && <div className="text-xs text-fg-muted">{p.error}</div>}
              </Td>
              <Td>{p.node ? `${p.hostname || ""} (${p.node.toUpperCase()})` : "—"}</Td>
              <Td>
                <Badge tone={partTone(p.status)}>{partStatusLabel(p.status)}</Badge>
              </Td>
              <Td>{p.product_version || "—"}</Td>
              <Td className="text-right">{p.status === "ok" ? fmtBytes(p.size) : "—"}</Td>
              <Td className="mono text-[11px]" title={p.sha256}>
                {p.sha256 ? p.sha256.slice(0, 16) + "..." : "—"}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
      <div className="text-xs font-semibold text-fg">The Plan in This Backup</div>
      <Table>
        <thead>
          <tr>
            <Th>Pair</Th>
            <Th>Nodes</Th>
          </tr>
        </thead>
        <tbody>
          {m.plan.pairs.map((p) => (
            <tr key={p.kind}>
              <Td>
                {p.product}
                {p.active && <span className="text-fg-muted">, Active: {p.active.toUpperCase()}</span>}
              </Td>
              <Td className="text-xs text-fg-muted">{p.nodes.map((n) => `${n.hostname} (${n.management || "—"})`).join(", ")}</Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}

/* ---------- restore ---------- */

function RestoreWizard({ entry, onClose }: { entry: Entry; onClose: () => void }) {
  const [step, setStep] = useState<WizardStep>("open");
  const [pass, setPass] = useState("");
  const [parts, setParts] = useState<string[]>([]);
  const [confirm, setConfirm] = useState("");
  const [job, setJob] = useState<number | undefined>();
  const insp = useInspect({ id: entry.id });
  const hints = insp.data?.restore ?? [];
  const wiz = { passphrase: pass, inspected: !!insp.data, parts, confirm };
  const go = useMutation({
    mutationFn: () => unwrap(api.POST("/backups/{id}/restore", { params: { path: { id: entry.id } }, body: { passphrase: pass, parts: parts as Parts, confirm } })),
    onSuccess: (r) => setJob(r.job_id),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const warnings = useMemo(() => restoreWarnings(hints, parts), [hints, parts]);
  const chosen = useMemo(() => orderedParts(hints, parts), [hints, parts]);
  const order: WizardStep[] = ["open", "parts", "confirm"];
  const next = () => setStep(order[order.indexOf(step) + 1]);
  const back = () => setStep(order[order.indexOf(step) - 1]);
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title={`Restore: ${entry.file}`}
      description="Replaces what the chosen products hold with this backup, through each product's own restore. Step by step, nothing changes until you type the word."
      footer={
        job !== undefined ? (
          <Button onClick={onClose}>Close</Button>
        ) : (
          <>
            <Button onClick={onClose}>Cancel</Button>
            {step !== "open" && <Button onClick={back}>Back</Button>}
            {step !== "confirm" ? (
              <Button variant="primary" disabled={!canAdvance(step, wiz)} onClick={next}>
                Next
              </Button>
            ) : (
              <Button variant="danger" disabled={!canAdvance(step, wiz)} loading={go.isPending} onClick={() => go.mutate()}>
                Restore Now
              </Button>
            )}
          </>
        )
      }
    >
      {job !== undefined ? (
        <JobCard id={job} title="Restore in Progress" />
      ) : (
        <div className="space-y-3">
          <div className="text-xs text-fg-muted">
            Step {order.indexOf(step) + 1} of 3: {step === "open" ? "Open the Backup" : step === "parts" ? "Choose the Parts" : "Confirm"}
          </div>
          {step === "open" && (
            <>
              <form
                className="flex items-end gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (pass)
                    insp.mutate(pass, {
                      onSuccess: (d) => setParts(defaultParts(d.restore)),
                    });
                }}
              >
                <div className="min-w-0 flex-1">
                  <Field label="Passphrase or Age Private Key">
                    <Input type="password" autoComplete="off" value={pass} onChange={(e) => setPass(e.target.value)} />
                  </Field>
                </div>
                <Button type="submit" variant="primary" loading={insp.isPending} disabled={!pass}>
                  Open and Check
                </Button>
              </form>
              <ErrorBox error={insp.error} />
              {insp.data && <Callout tone="info" title="Backup Verified">Every part matches its checksum. Press Next to choose what to restore.</Callout>}
            </>
          )}
          {step === "parts" && (
            <div className="space-y-2">
              {hints
                .filter((h) => h.order > 0 || !h.restorable)
                .sort((a, b) => (a.order || 99) - (b.order || 99))
                .map((h) => (
                  <label key={h.kind} className={`flex gap-3 rounded-md border border-line px-3 py-2 ${h.restorable ? "" : "opacity-60"}`}>
                    <input
                      type="checkbox"
                      className="mt-1"
                      disabled={!h.restorable}
                      checked={parts.includes(h.kind)}
                      onChange={(e) => setParts(e.target.checked ? [...parts, h.kind] : parts.filter((k) => k !== h.kind))}
                    />
                    <div className="min-w-0 text-sm">
                      <div className="font-medium text-fg">
                        {h.order > 0 ? `${h.order}. ` : ""}
                        {partName(h.kind)}
                      </div>
                      <div className="text-xs text-fg-muted">{h.impact}</div>
                      {h.version_note && (
                        <div className="text-xs text-fg-muted">
                          Version: {h.version_note}
                          {h.current_version ? ` Running now: ${h.current_version}.` : ""}
                        </div>
                      )}
                      {h.warning && <div className="text-xs text-warn">{h.warning}</div>}
                      {!h.restorable && h.reason && <div className="text-xs text-err">Cannot Restore: {h.reason}</div>}
                    </div>
                  </label>
                ))}
            </div>
          )}
          {step === "confirm" && (
            <div className="space-y-3">
              <div className="text-sm text-fg">They are restored in this order, and it stops at the first one that fails:</div>
              <ol className="list-decimal pl-5 text-sm text-fg">
                {chosen.map((h) => (
                  <li key={h.kind}>{partName(h.kind)}</li>
                ))}
              </ol>
              {warnings.map((w) => (
                <Callout key={w} tone="warn">
                  {w}
                </Callout>
              ))}
              <Callout tone="info">
                Each product makes a safety copy of itself first. The standby node of a core, IMS or EasyDNS pair follows its active node by the pair's own replication.
              </Callout>
              <Field label={`Type ${RESTORE_WORD} to Confirm`}>
                <Input value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" />
              </Field>
            </div>
          )}
        </div>
      )}
    </Dialog>
  );
}

/* ---------- schedule ---------- */

function ScheduleTab() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: SCHEDULE, queryFn: () => unwrap(api.GET("/backups/schedule")), refetchInterval: 5000 });
  const [draft, setDraft] = useState<Schedule | undefined>();
  const cur = q.data;
  useEffect(() => {
    if (cur && !draft) setDraft(cur);
  }, [cur, draft]);
  const save = useMutation({
    mutationFn: (s: Schedule) =>
      unwrap(api.PUT("/backups/schedule", { body: { enabled: s.enabled, frequency: s.frequency, time: s.time, weekday: s.weekday, keep: s.keep, recipient: s.recipient.trim() } })),
    onSuccess: (s) => {
      toast.success("Schedule saved");
      setDraft(s);
      void qc.invalidateQueries({ queryKey: SCHEDULE });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  if (q.isLoading || !draft || !cur) return <Spinner className="m-6" />;
  const problem = scheduleProblem(draft);
  const set = (p: Partial<Schedule>) => setDraft({ ...draft, ...p });
  return (
    <Card>
      <CardHeader
        title="Scheduled Backup"
        description={`Now: ${scheduleWords(cur)}${cur.next_run ? `. Next Run: ${fmtTime(cur.next_run)}` : ""}`}
        actions={
          <Button variant="primary" disabled={!!problem} loading={save.isPending} onClick={() => save.mutate(draft)}>
            Save
          </Button>
        }
      />
      <div className="space-y-4 p-4">
        <ErrorBox error={q.error} />
        <Callout tone="info" title="No Passphrase on This Machine">
          Scheduled backups are encrypted to an age public key, so nothing secret is kept here. Make a key pair with <span className="mono">age-keygen</span>, paste the public key (age1...), and keep the private key somewhere safe: it is what opens the backups.
        </Callout>
        <div className="flex items-center gap-3">
          <Switch checked={draft.enabled} onCheckedChange={(v) => set({ enabled: v })} label="Scheduled backup" />
          <span className="text-sm text-fg">{draft.enabled ? "On" : "Off"}</span>
        </div>
        <div className="grid gap-3 sm:grid-cols-4">
          <Field label="How Often">
            <Select value={draft.frequency} onChange={(e) => set({ frequency: e.target.value as Schedule["frequency"] })}>
              <option value="daily">Daily</option>
              <option value="weekly">Weekly</option>
            </Select>
          </Field>
          {draft.frequency === "weekly" && (
            <Field label="Day">
              <Select value={draft.weekday} onChange={(e) => set({ weekday: Number(e.target.value) })}>
                {[0, 1, 2, 3, 4, 5, 6].map((d) => (
                  <option key={d} value={d}>
                    {weekdayName(d)}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          <Field label="Time (UTC)" hint="HH:MM">
            <Input value={draft.time} onChange={(e) => set({ time: e.target.value })} />
          </Field>
          <Field label="Keep" hint="Scheduled backups; manual ones are never deleted.">
            <Input type="number" min={1} max={365} value={draft.keep} onChange={(e) => set({ keep: Number(e.target.value) })} />
          </Field>
        </div>
        <Field label="Age Public Key" error={problem || undefined}>
          <Input className="mono" placeholder="age1..." value={draft.recipient} onChange={(e) => set({ recipient: e.target.value })} />
        </Field>
        <div className="text-xs text-fg-muted">
          Last Run: {cur.last_run ? fmtTime(cur.last_run) : "Never"}
          {cur.last_status ? `, Result: ${cur.last_status}` : ""}
          {cur.last_backup ? `, Backup: ${cur.last_backup}` : ""}
          {cur.last_error ? `, Error: ${cur.last_error}` : ""}
        </div>
      </div>
    </Card>
  );
}

/* ---------- deploy (P4) ---------- */

function DeployTab() {
  return (
    <Card>
      <Empty icon={<Rocket className="size-6" />} title="Coming with Deploy (P4)">
        Deploying a new cluster from a backup belongs to the Deploy phase, which is not built yet. The plan in every backup (pairs, nodes, names, addresses, product versions) is already in a shape Deploy can read: open a backup with Inspect to see it.
        <div className="mt-4">
          <Button disabled>Deploy a New Cluster From a Backup</Button>
        </div>
      </Empty>
    </Card>
  );
}
