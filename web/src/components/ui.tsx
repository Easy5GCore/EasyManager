import * as React from "react";
import {
  Dialog as RDialog,
  Switch as RSwitch,
  Tooltip as RTooltip,
  DropdownMenu as RMenu,
} from "radix-ui";
import { useRouter } from "@tanstack/react-router";
import {
  AlertTriangle,
  BookOpen,
  Info,
  Loader2,
  OctagonAlert,
  X,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { useDocsForRoute } from "@/lib/docs/meta";

// Shared primitives, styled after EasyRMM's component vocabulary: flat bordered
// surfaces with hairline shadows, 6px controls, 8px cards, 12px dialogs, soft
// tone fills for status.

/* ---------- Button ---------- */

type ButtonVariant = "primary" | "secondary" | "ghost" | "danger" | "outline";
type ButtonSize = "sm" | "md" | "icon";

const buttonBase =
  "inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-md border font-medium transition-colors select-none disabled:cursor-not-allowed disabled:opacity-55";
const buttonVariants: Record<ButtonVariant, string> = {
  primary:
    "border-transparent bg-accent text-accent-fg shadow-xs hover:bg-accent-strong",
  secondary: "border-line bg-surface text-fg shadow-xs hover:bg-surface-3",
  outline: "border-line bg-transparent text-fg hover:bg-surface-3",
  ghost: "border-transparent bg-transparent text-fg hover:bg-surface-3",
  danger:
    "border-transparent bg-err text-white shadow-xs hover:opacity-90 dark:text-[#1a0606]",
};
const buttonSizes: Record<ButtonSize, string> = {
  sm: "h-7 px-2.5 text-xs",
  md: "h-8.5 px-3.5 text-sm",
  icon: "size-8 px-0",
};

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  (
    {
      className,
      variant = "secondary",
      size = "md",
      loading,
      children,
      disabled,
      ...props
    },
    ref,
  ) => (
    <button
      ref={ref}
      className={cn(
        buttonBase,
        buttonVariants[variant],
        buttonSizes[size],
        // Icon-only ghost buttons are quiet until hovered, like EasyRMM's IconButton.
        size === "icon" && variant === "ghost" && "text-fg-muted hover:text-fg",
        className,
      )}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      {...props}
    >
      {loading && <Loader2 className="size-4 animate-spin" aria-hidden />}
      {children}
    </button>
  ),
);
Button.displayName = "Button";

/* ---------- Inputs ---------- */

const fieldBase =
  "rounded-md border border-line bg-surface text-sm text-fg shadow-xs transition-colors placeholder:text-fg-subtle focus:border-accent focus:outline-none focus:ring-2 focus:ring-accent/30 disabled:cursor-not-allowed disabled:opacity-60 aria-[invalid=true]:border-err aria-[invalid=true]:focus:ring-err/30";

export const Input = React.forwardRef<
  HTMLInputElement,
  React.InputHTMLAttributes<HTMLInputElement>
>(({ className, ...props }, ref) => (
  <input
    ref={ref}
    className={cn(fieldBase, "h-8.5 w-full px-3", className)}
    {...props}
  />
));
Input.displayName = "Input";

export const Textarea = React.forwardRef<
  HTMLTextAreaElement,
  React.TextareaHTMLAttributes<HTMLTextAreaElement>
>(({ className, ...props }, ref) => (
  <textarea
    ref={ref}
    className={cn(fieldBase, "w-full px-3 py-1.5", className)}
    {...props}
  />
));
Textarea.displayName = "Textarea";

export function Select({
  className,
  ...props
}: React.SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      className={cn(fieldBase, "h-8.5 pr-8 pl-3", className)}
      {...props}
    />
  );
}

export function Label({
  className,
  ...props
}: React.LabelHTMLAttributes<HTMLLabelElement>) {
  return (
    <label
      className={cn("mb-1 block text-xs font-medium text-fg-muted", className)}
      {...props}
    />
  );
}

export function Field({
  label,
  hint,
  children,
  error,
}: {
  label: string;
  hint?: React.ReactNode;
  error?: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1">
      <Label className="mb-0">{label}</Label>
      {children}
      {error ? (
        <p className="text-xs text-err">{error}</p>
      ) : hint ? (
        <p className="text-xs text-fg-subtle">{hint}</p>
      ) : null}
    </div>
  );
}

export function Switch({
  checked,
  onCheckedChange,
  disabled,
  label,
}: {
  checked: boolean;
  onCheckedChange: (v: boolean) => void;
  disabled?: boolean;
  label?: string;
}) {
  return (
    <RSwitch.Root
      checked={checked}
      onCheckedChange={onCheckedChange}
      disabled={disabled}
      aria-label={label}
      className="relative h-4.5 w-8 shrink-0 rounded-full bg-line-strong transition-colors data-[state=checked]:bg-accent disabled:cursor-not-allowed disabled:opacity-55"
    >
      <RSwitch.Thumb className="block size-3.5 translate-x-0.5 rounded-full bg-white shadow-xs transition-transform data-[state=checked]:translate-x-[15px]" />
    </RSwitch.Root>
  );
}

/* ---------- Display ---------- */

type Tone = "neutral" | "ok" | "warn" | "err" | "info" | "accent" | "violet";
const tones: Record<Tone | "pink", string> = {
  neutral: "bg-neutral-soft text-fg-muted",
  ok: "bg-ok-soft text-ok",
  warn: "bg-warn-soft text-warn",
  err: "bg-err-soft text-err",
  info: "bg-info-soft text-info",
  accent: "bg-accent-soft text-accent",
  violet: "bg-violet-soft text-violet",
  pink: "bg-pink-soft text-pink",
};

export function Badge({
  tone = "neutral",
  className,
  children,
  ...rest
}: React.HTMLAttributes<HTMLSpanElement> & { tone?: Tone | "pink" }) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap",
        tones[tone],
        className,
      )}
      {...rest}
    >
      {children}
    </span>
  );
}

export function Dot({
  tone = "neutral",
  pulse,
}: {
  tone?: Tone;
  pulse?: boolean;
}) {
  const c = {
    neutral: "bg-fg-subtle",
    ok: "bg-ok",
    warn: "bg-warn",
    err: "bg-err",
    info: "bg-info",
    accent: "bg-accent",
    violet: "bg-violet",
  }[tone];
  return (
    <span className="relative inline-flex size-2 shrink-0">
      {pulse && (
        <span
          className={cn(
            "absolute inline-flex size-full animate-ping rounded-full opacity-60",
            c,
          )}
        />
      )}
      <span className={cn("relative inline-flex size-2 rounded-full", c)} />
    </span>
  );
}

export function Card({
  className,
  ...props
}: React.HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("panel", className)} {...props} />;
}

export function CardHeader({
  title,
  description,
  actions,
  className,
}: {
  title: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-wrap items-start justify-between gap-x-4 gap-y-2 border-b border-line px-4 py-2.5",
        className,
      )}
    >
      <div className="min-w-0">
        <h3 className="text-sm font-semibold text-fg">{title}</h3>
        {description && (
          <p className="mt-0.5 text-xs text-fg-muted">{description}</p>
        )}
      </div>
      {actions && (
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          {actions}
        </div>
      )}
    </div>
  );
}

export function PageHeader({
  title,
  description,
  actions,
  icon,
}: {
  title: string;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  icon?: React.ReactNode;
}) {
  return (
    <div className="mb-5 flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-1 items-center gap-3">
        {icon && (
          <div className="grid size-9 shrink-0 place-items-center rounded-lg border border-line bg-surface text-accent shadow-xs">
            {icon}
          </div>
        )}
        <div className="min-w-0">
          <div className="flex min-w-0 items-center gap-1.5">
            <h1 className="truncate text-xl font-semibold text-fg">{title}</h1>
            <PageDocs />
          </div>
          {description && (
            <div className="mt-0.5 text-sm text-fg-muted">{description}</div>
          )}
        </div>
      </div>
      {actions && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 sm:justify-end">
          {actions}
        </div>
      )}
    </div>
  );
}

/**
 * The shared bottom bar for page-level state and Save / Deploy buttons:
 * state badges, then Discard, Save and the primary deploy button, centred
 * below the page content. Sticky, so a long page keeps it in view.
 */
export function PageActionBar({
  children,
  className,
}: {
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "sticky bottom-0 z-20 mt-6 flex flex-wrap items-center justify-center gap-2 border-t border-line bg-bg py-3",
        className,
      )}
    >
      {children}
    </div>
  );
}

/**
 * The documentation for the current page, beside its title: a link to the
 * page whose front matter lists this route, or a menu when several do.
 */
export function PageDocs() {
  const docs = useDocsForRoute();
  const router = useRouter();
  if (docs.length === 0) return null;
  const open = (href: string) => router.navigate({ href });
  const cls =
    "inline-flex size-7 shrink-0 items-center justify-center rounded-md text-fg-subtle hover:bg-surface-3 hover:text-accent";
  if (docs.length === 1) {
    return (
      <Tip content={`Documentation: ${docs[0].title}`}>
        <a
          href={docs[0].path}
          className={cls}
          aria-label={`Documentation: ${docs[0].title}`}
          onClick={(e) => {
            if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey) return;
            e.preventDefault();
            open(docs[0].path);
          }}
        >
          <BookOpen className="size-4" aria-hidden />
        </a>
      </Tip>
    );
  }
  return (
    <Menu
      align="start"
      trigger={
        <button type="button" className={cls} aria-label="Documentation for this page" title="Documentation">
          <BookOpen className="size-4" aria-hidden />
        </button>
      }
    >
      <div className="px-2.5 pt-1 pb-1.5 text-[11px] font-semibold tracking-wide text-fg-subtle uppercase">
        Documentation
      </div>
      {docs.slice(0, 8).map((d) => (
        <MenuItem key={d.path} onSelect={() => open(d.path)}>
          <BookOpen className="size-3.5 text-fg-subtle" aria-hidden />
          {d.title}
        </MenuItem>
      ))}
    </Menu>
  );
}

export function Spinner({ className }: { className?: string }) {
  return (
    <Loader2 className={cn("size-4 animate-spin text-fg-muted", className)} />
  );
}

export function Empty({
  icon,
  title,
  children,
}: {
  icon?: React.ReactNode;
  title: string;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 px-4 py-10 text-center">
      {icon && <div className="text-fg-subtle">{icon}</div>}
      <p className="font-medium text-fg">{title}</p>
      {children && (
        <div className="max-w-md text-sm text-fg-muted">{children}</div>
      )}
    </div>
  );
}

export function ErrorBox({
  error,
  className,
}: {
  error: unknown;
  className?: string;
}) {
  if (!error) return null;
  const msg = error instanceof Error ? error.message : String(error);
  return (
    <div
      role="alert"
      className={cn(
        "flex gap-2.5 rounded-md border border-err/40 bg-err-soft px-3 py-2.5 text-sm text-fg",
        className,
      )}
    >
      <OctagonAlert className="mt-0.5 size-4 shrink-0 text-err" aria-hidden />
      <div className="min-w-0 break-words">{msg}</div>
    </div>
  );
}

const calloutTones: Record<Tone, { box: string; icon: string }> = {
  neutral: { box: "border-line bg-neutral-soft", icon: "text-fg-muted" },
  ok: { box: "border-ok/40 bg-ok-soft", icon: "text-ok" },
  warn: { box: "border-warn/40 bg-warn-soft", icon: "text-warn" },
  err: { box: "border-err/40 bg-err-soft", icon: "text-err" },
  info: { box: "border-info/40 bg-info-soft", icon: "text-info" },
  accent: { box: "border-accent/40 bg-accent-soft", icon: "text-accent" },
  violet: { box: "border-violet/40 bg-violet-soft", icon: "text-violet" },
};

export function Callout({
  tone = "info",
  title,
  children,
  className,
}: {
  tone?: Tone;
  title?: string;
  children?: React.ReactNode;
  className?: string;
}) {
  const Icon = tone === "warn" || tone === "err" ? AlertTriangle : Info;
  return (
    <div
      className={cn(
        "flex gap-2.5 rounded-md border px-3 py-2.5 text-sm",
        calloutTones[tone].box,
        className,
      )}
    >
      <Icon
        className={cn("mt-0.5 size-4 shrink-0", calloutTones[tone].icon)}
        aria-hidden
      />
      <div className="min-w-0 text-fg">
        {title && <p className="font-medium">{title}</p>}
        {children && (
          <div className={cn(title && "mt-0.5", "text-fg/90")}>{children}</div>
        )}
      </div>
    </div>
  );
}

/* ---------- Table ---------- */

export function Table({
  className,
  ...props
}: React.TableHTMLAttributes<HTMLTableElement>) {
  return (
    <div className="relative overflow-x-auto">
      <table
        className={cn("w-full border-collapse text-left text-sm", className)}
        {...props}
      />
    </div>
  );
}
export function Th({
  className,
  ...props
}: React.ThHTMLAttributes<HTMLTableCellElement>) {
  return (
    <th
      className={cn(
        "label-caps border-b border-line bg-surface-2 px-3 py-2 whitespace-nowrap",
        className,
      )}
      {...props}
    />
  );
}
export function Td({
  className,
  ...props
}: React.TdHTMLAttributes<HTMLTableCellElement>) {
  return (
    <td
      className={cn("border-b border-line px-3 py-2 align-middle", className)}
      {...props}
    />
  );
}

/* ---------- Dialog ---------- */

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  wide,
  full,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  title: React.ReactNode;
  description?: React.ReactNode;
  children: React.ReactNode;
  footer?: React.ReactNode;
  wide?: boolean;
  full?: boolean;
}) {
  return (
    <RDialog.Root open={open} onOpenChange={onOpenChange}>
      <RDialog.Portal>
        <RDialog.Overlay className="fixed inset-0 z-40 bg-[rgb(2_6_23/0.6)]" />
        <RDialog.Content
          className={cn(
            "fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col rounded-xl border border-line bg-surface text-fg shadow-2xl",
            full ? "h-[90vh] max-w-[1400px]" : wide ? "max-w-3xl" : "max-w-md",
          )}
        >
          <div className="flex items-start justify-between gap-3 border-b border-line px-5 py-3.5">
            <div className="min-w-0">
              <RDialog.Title className="text-base font-semibold">
                {title}
              </RDialog.Title>
              {description ? (
                <RDialog.Description className="mt-0.5 text-sm text-fg-muted">
                  {description}
                </RDialog.Description>
              ) : (
                <RDialog.Description className="sr-only">
                  {typeof title === "string" ? title : "Dialog"}
                </RDialog.Description>
              )}
            </div>
            <RDialog.Close
              className="rounded-md p-1 text-fg-muted hover:bg-surface-3 hover:text-fg"
              aria-label="Close"
            >
              <X className="size-4" />
            </RDialog.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-auto px-5 py-4">
            {children}
          </div>
          {footer && (
            <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line px-5 py-3">
              {footer}
            </div>
          )}
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

export function Confirm({
  open,
  onOpenChange,
  title,
  children,
  confirmLabel = "Confirm",
  danger,
  onConfirm,
  loading,
  confirmDisabled,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  title: string;
  children?: React.ReactNode;
  confirmLabel?: string;
  danger?: boolean;
  onConfirm: () => void;
  loading?: boolean;
  confirmDisabled?: boolean;
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button
            variant={danger ? "danger" : "primary"}
            onClick={onConfirm}
            loading={loading}
            disabled={confirmDisabled}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div className="text-sm text-fg">{children}</div>
    </Dialog>
  );
}

/* ---------- Tooltip & menu ---------- */

export function Tip({
  content,
  children,
  side = "top",
}: {
  content: React.ReactNode;
  children: React.ReactNode;
  side?: "top" | "bottom" | "left" | "right";
}) {
  return (
    <RTooltip.Root delayDuration={250}>
      <RTooltip.Trigger asChild>{children}</RTooltip.Trigger>
      <RTooltip.Portal>
        <RTooltip.Content
          side={side}
          sideOffset={5}
          className="z-50 max-w-xs rounded-md border border-line bg-surface px-2 py-1 text-xs text-fg shadow-lg"
        >
          {content}
        </RTooltip.Content>
      </RTooltip.Portal>
    </RTooltip.Root>
  );
}

export const TooltipProvider = RTooltip.Provider;

export function Menu({
  trigger,
  children,
  align = "end",
}: {
  trigger: React.ReactNode;
  children: React.ReactNode;
  align?: "start" | "end";
}) {
  return (
    <RMenu.Root>
      <RMenu.Trigger asChild>{trigger}</RMenu.Trigger>
      <RMenu.Portal>
        <RMenu.Content
          align={align}
          sideOffset={4}
          className="z-50 min-w-48 rounded-lg border border-line bg-surface p-1 text-sm shadow-lg"
        >
          {children}
        </RMenu.Content>
      </RMenu.Portal>
    </RMenu.Root>
  );
}

export function MenuItem({
  onSelect,
  children,
  danger,
  disabled,
}: {
  onSelect?: () => void;
  children: React.ReactNode;
  danger?: boolean;
  disabled?: boolean;
}) {
  return (
    <RMenu.Item
      onSelect={onSelect}
      disabled={disabled}
      className={cn(
        "flex cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 whitespace-nowrap outline-none data-[disabled]:cursor-not-allowed data-[disabled]:opacity-55 data-[highlighted]:bg-surface-3",
        danger ? "text-err" : "text-fg",
      )}
    >
      {children}
    </RMenu.Item>
  );
}

export const MenuSeparator = () => (
  <RMenu.Separator className="my-1 h-px bg-line" />
);

/* ---------- Segmented control ---------- */

export function Segmented<T extends string>({
  value,
  onChange,
  options,
}: {
  value: T;
  onChange: (v: T) => void;
  options: {
    value: T;
    label: React.ReactNode;
    disabled?: boolean;
    title?: string;
  }[];
}) {
  return (
    <div
      className="inline-flex flex-wrap justify-center gap-0.5 rounded-md border border-line bg-surface-2 p-0.5"
      role="tablist"
    >
      {options.map((o) => (
        <button
          key={o.value}
          role="tab"
          aria-selected={value === o.value}
          disabled={o.disabled}
          title={o.title}
          onClick={() => onChange(o.value)}
          className={cn(
            "inline-flex h-7 items-center gap-1.5 rounded px-2.5 text-xs font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-40",
            value === o.value
              ? "bg-surface text-fg shadow-xs"
              : "text-fg-muted hover:text-fg",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}
