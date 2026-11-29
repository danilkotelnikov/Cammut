// The small set of parts every page is built from. Their look lives in kit.css (cream paper, brown accent, ink focus ring).
// Rules they keep: a state is a dot and a word; a list of choices is an own list, never a native select; helper text sits
// in a hint that opens on request; a dialog removes its content when it closes, so typed secrets do not stay in the page.
import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type FocusEvent, type KeyboardEvent, type ReactNode } from "react"
import { createPortal } from "react-dom"
import { CheckIcon, DownIcon, InfoIcon, MoreIcon } from "./components/icons"

const cx = (...parts: (string | false | null | undefined)[]) => parts.filter(Boolean).join(" ")

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & { variant?: "primary" | "ghost"; size?: "sm" | "lg"; icon?: boolean; busy?: boolean }

export function Button({ variant, size, icon, busy, className, type = "button", disabled, children, ...rest }: ButtonProps) {
  return (
    <button type={type} className={cx("cm-btn", variant, size, icon && "icon", className)} disabled={disabled || busy} aria-busy={busy || undefined} {...rest}>
      {children}
    </button>
  )
}

export type StatusKind = "ok" | "warn" | "bad" | "idle"

export function Status({ kind, children }: { kind: StatusKind; children: ReactNode }) {
  return (
    <span className="cm-status">
      <i className={cx("cm-dot", kind !== "idle" && kind)} aria-hidden="true" />
      {children}
    </span>
  )
}

export function Scopes({ list, none = "None" }: { list: string[]; none?: string }) {
  if (list.length === 0) return <span className="cm-muted cm-small">{none}</span>
  // a scope typed twice (once by default, once by hand) is one scope
  const unique = [...new Set(list)]
  return (
    <>
      {unique.map((s) => (
        <span key={s} className="cm-scope">
          {s}
        </span>
      ))}
    </>
  )
}

export function Tag({ children, className, warn }: { children: ReactNode; className?: string; warn?: boolean }) {
  return <span className={cx("cm-tag", warn && "warn", className)}>{children}</span>
}

export type NoteKind = "ok" | "warn" | "err"

// "quiet" keeps the message out of the live region, so a screen reader does not read a one-time secret aloud by itself.
export function Note({ kind = "ok", title, children, label, quiet }: { kind?: NoteKind; title?: ReactNode; children?: ReactNode; label?: string; quiet?: boolean }) {
  return (
    <div className={cx("cm-note", kind)} role={quiet ? "group" : kind === "err" ? "alert" : "status"} aria-label={label}>
      <i className={cx("cm-dot", kind === "err" ? "bad" : kind)} aria-hidden="true" />
      <div className="t">
        {title ? <b>{title}</b> : null}
        {title && children ? " " : null}
        {children}
      </div>
    </div>
  )
}

// A layer that opens under its button: a hint, a choice list or a row menu. It closes on a click outside, on Escape,
// and when the keyboard focus leaves it.
function usePop() {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    if (!open) return
    const down = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener("mousedown", down)
    return () => document.removeEventListener("mousedown", down)
  }, [open])
  const trigger = () => box.current?.querySelector<HTMLElement>("button")
  const onBlur = (e: FocusEvent) => {
    if (open && e.relatedTarget instanceof Node && box.current && !box.current.contains(e.relatedTarget)) setOpen(false)
  }
  const onKeyDown = (e: KeyboardEvent) => {
    if (!open) return
    if (e.key === "Escape") {
      e.preventDefault()
      e.stopPropagation()
      setOpen(false)
      trigger()?.focus()
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      const options = [...(box.current?.querySelectorAll<HTMLElement>(".cm-opt") ?? [])]
      if (options.length === 0) return
      e.preventDefault()
      const at = options.indexOf(document.activeElement as HTMLElement)
      const next = e.key === "ArrowDown" ? Math.min(options.length - 1, at + 1) : Math.max(0, at - 1)
      options[next].focus()
    }
  }
  const close = () => {
    setOpen(false)
    trigger()?.focus()
  }
  return { open, setOpen, box, onBlur, onKeyDown, close }
}

// When a list opens, the chosen entry (or the first one) takes the focus.
function useFocusFirst(open: boolean, box: React.RefObject<HTMLSpanElement | null>) {
  useEffect(() => {
    if (!open) return
    const first = box.current?.querySelector<HTMLElement>('.cm-opt[aria-selected="true"]') ?? box.current?.querySelector<HTMLElement>(".cm-opt")
    first?.focus()
  }, [open, box])
}

export function Hint({ label, text, right }: { label: string; text: ReactNode; right?: boolean }) {
  const pop = usePop()
  return (
    <span className="cm-pop" ref={pop.box} onBlur={pop.onBlur} onKeyDown={pop.onKeyDown}>
      <button type="button" className="cm-hintb" aria-expanded={pop.open} aria-label={`More about ${label}`} onClick={() => pop.setOpen((o) => !o)}>
        <InfoIcon />
      </button>
      {pop.open ? (
        <span className={cx("cm-hint", right && "right")} role="note">
          {text}
        </span>
      ) : null}
    </span>
  )
}

export type Option<T extends string = string> = { value: T; label: string }

export function Pick<T extends string>({ label, value, options, onChange, hint, line, up }: { label: string; value: T; options: Option<T>[]; onChange: (value: T) => void; hint?: ReactNode; line?: string; up?: boolean }) {
  const pop = usePop()
  const labelId = useId()
  const listId = useId()
  useFocusFirst(pop.open, pop.box)
  const current = options.find((o) => o.value === value) ?? options[0]
  return (
    <div className="cm-field">
      <span className="lab">
        <span id={labelId}>{label}</span>
        {hint ? <Hint label={label} text={hint} /> : null}
      </span>
      <span className="cm-pop" ref={pop.box} onBlur={pop.onBlur} onKeyDown={pop.onKeyDown}>
        <button type="button" className="cm-pick" role="combobox" aria-haspopup="listbox" aria-expanded={pop.open} aria-controls={pop.open ? listId : undefined} aria-labelledby={labelId} onClick={() => pop.setOpen((o) => !o)}>
          <span>{current?.label ?? ""}</span>
          <DownIcon />
        </button>
        {pop.open ? (
          <ul className={cx("cm-list", up && "up")} role="listbox" id={listId} aria-labelledby={labelId}>
            {options.map((o) => (
              <li key={o.value} role="none">
                <button
                  type="button"
                  className="cm-opt"
                  role="option"
                  aria-selected={o.value === value}
                  onClick={() => {
                    onChange(o.value)
                    pop.close()
                  }}
                >
                  {o.label}
                  {o.value === value ? <CheckIcon /> : null}
                </button>
              </li>
            ))}
          </ul>
        ) : null}
      </span>
      {line ? <span className="cm-help">{line}</span> : null}
    </div>
  )
}

export type MenuItem = { label: string; onSelect: () => void }

export function Menu({ name, items }: { name: string; items: MenuItem[] }) {
  const pop = usePop()
  useFocusFirst(pop.open, pop.box)
  return (
    <span className="cm-pop" ref={pop.box} onBlur={pop.onBlur} onKeyDown={pop.onKeyDown}>
      <button type="button" className="cm-btn icon" aria-haspopup="menu" aria-expanded={pop.open} aria-label={`More actions for ${name}`} onClick={() => pop.setOpen((o) => !o)}>
        <MoreIcon />
      </button>
      {pop.open ? (
        <ul className="cm-list right" role="menu" aria-label={`Actions for ${name}`}>
          {items.map((item) => (
            <li key={item.label} role="none">
              <button
                type="button"
                className="cm-opt"
                role="menuitem"
                onClick={() => {
                  pop.close()
                  item.onSelect()
                }}
              >
                {item.label}
              </button>
            </li>
          ))}
        </ul>
      ) : null}
    </span>
  )
}

export function Switch({ checked, onChange, label }: { checked: boolean; onChange: (checked: boolean) => void; label: string }) {
  return (
    <span className="cm-sw">
      <input type="checkbox" role="switch" aria-label={label} checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <i aria-hidden="true" />
    </span>
  )
}

export function Seg<T extends string>({ label, value, options, onChange, tabs, wide }: { label: string; value: T; options: Option<T>[]; onChange: (value: T) => void; tabs?: boolean; wide?: boolean }) {
  return (
    <div className={cx("cm-seg", wide && "wide")} role={tabs ? "tablist" : "group"} aria-label={label}>
      {options.map((o) =>
        tabs ? (
          <button key={o.value} type="button" role="tab" aria-selected={o.value === value} onClick={() => onChange(o.value)}>
            {o.label}
          </button>
        ) : (
          <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>
            {o.label}
          </button>
        ),
      )}
    </div>
  )
}

type FieldProps = { label: string; value: string; onChange: (value: string) => void; hint?: ReactNode; line?: string; placeholder?: string; mono?: boolean; required?: boolean; invalid?: boolean; maxLength?: number }

export function TextInput({ label, value, onChange, hint, line, placeholder, mono, required, invalid, maxLength, type = "text" }: FieldProps & { type?: "text" | "password" }) {
  const id = useId()
  return (
    <div className="cm-field">
      <span className="lab">
        <label htmlFor={id}>{label}</label>
        {hint ? <Hint label={label} text={hint} /> : null}
      </span>
      <input
        id={id}
        className={cx("cm-input", mono && "mono")}
        type={type}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        required={required}
        aria-invalid={invalid || undefined}
        maxLength={maxLength}
        autoComplete={type === "password" ? "new-password" : "off"}
        spellCheck={false}
      />
      {line ? <span className="cm-help">{line}</span> : null}
    </div>
  )
}

export function TextArea({ label, value, onChange, hint, line, placeholder, rows = 3, invalid }: FieldProps & { rows?: number }) {
  const id = useId()
  return (
    <div className="cm-field">
      <span className="lab">
        <label htmlFor={id}>{label}</label>
        {hint ? <Hint label={label} text={hint} /> : null}
      </span>
      <textarea id={id} className="cm-textarea" rows={rows} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} aria-invalid={invalid || undefined} spellCheck={false} />
      {line ? <span className="cm-help">{line}</span> : null}
    </div>
  )
}

export function PageHead({ title, line, hint, action }: { title: string; line: string; hint?: ReactNode; action?: ReactNode }) {
  return (
    <div className="cm-head">
      <div>
        <h1>{title}</h1>
        <p>
          {line}
          {hint ? <> <Hint label={title} text={hint} /></> : null}
        </p>
      </div>
      {action}
    </div>
  )
}

const focusable = "button:not([disabled]), input:not([disabled]), textarea:not([disabled]), a[href], [tabindex='0']"

export function Dialog({ open, title, onClose, children, footer }: { open: boolean; title: string; onClose: () => void; children: ReactNode; footer?: ReactNode }) {
  const panel = useRef<HTMLDivElement>(null)
  const headingId = useId()
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    if (!open) return
    const back = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const el = panel.current
    const first = el?.querySelector<HTMLElement>("input, textarea, .cm-pick") ?? el?.querySelector<HTMLElement>("button")
    first?.focus()
    // The keys are heard on the whole page, so Escape and the Tab ring still work after a click on plain text in the
    // dialog, or after an open list closed under the focus. A list or a hint that handled Escape itself is left alone.
    const onKey = (e: globalThis.KeyboardEvent) => {
      const box = panel.current
      if (!box || e.defaultPrevented) return
      if (e.key === "Escape") {
        e.preventDefault()
        close.current()
      } else if (e.key === "Tab") {
        const list = [...box.querySelectorAll<HTMLElement>(focusable)]
        if (list.length === 0) return
        const firstStop = list[0]
        const lastStop = list[list.length - 1]
        const at = document.activeElement
        if (!box.contains(at) || at === box) {
          e.preventDefault()
          ;(e.shiftKey ? lastStop : firstStop).focus()
        } else if (e.shiftKey && at === firstStop) {
          e.preventDefault()
          lastStop.focus()
        } else if (!e.shiftKey && at === lastStop) {
          e.preventDefault()
          firstStop.focus()
        }
      }
    }
    document.addEventListener("keydown", onKey)
    return () => {
      document.removeEventListener("keydown", onKey)
      // the control that opened the dialog may be gone (a revoked row has no menu); the page takes the focus then
      if (back && back.isConnected) back.focus()
      else document.getElementById("main")?.focus()
    }
  }, [open])
  if (!open) return null
  return createPortal(
    <div
      className="cm-scrim"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div ref={panel} className="cm-dialog" role="dialog" aria-modal="true" aria-labelledby={headingId} tabIndex={-1}>
        <h2 id={headingId}>{title}</h2>
        {children}
        {footer ? <div className="cm-actions">{footer}</div> : null}
      </div>
    </div>,
    document.body,
  )
}

// A dangerous action asks first. The dialog names the thing in its title and states the consequence in one sentence.
export function Confirm({ open, title, body, confirmLabel, busy, onClose, onConfirm }: { open: boolean; title: string; body: ReactNode; confirmLabel: string; busy?: boolean; onClose: () => void; onConfirm: () => void }) {
  return (
    <Dialog
      open={open}
      title={title}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" busy={busy} onClick={onConfirm}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      <p>{body}</p>
    </Dialog>
  )
}

export function CopyField({ label, value, testId }: { label: string; value: string; testId?: string }) {
  const [copied, setCopied] = useState(false)
  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }
  return (
    <div className="cm-field">
      <span className="lab">{label}</span>
      <span className="cm-copy">
        <code className="cm-secret mono" data-testid={testId}>
          {value}
        </code>
        <Button size="sm" aria-label={`Copy ${label}`} onClick={() => void copy()}>
          {copied ? "Copied" : "Copy"}
        </Button>
      </span>
    </div>
  )
}
