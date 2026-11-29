import type { ReactNode } from "react"
import { Note, type NoteKind } from "../kit"

export type BannerStatus = "default" | "accent" | "success" | "warning" | "danger"

const kinds: Record<BannerStatus, NoteKind> = { default: "ok", accent: "ok", success: "ok", warning: "warn", danger: "err" }

/** A message on the page: an error (the default), a warning or a result. */
export function Banner({ status = "danger", title, children }: { status?: BannerStatus; title: string; children?: ReactNode }) {
  return children ? (
    <Note kind={kinds[status]} title={title}>
      {children}
    </Note>
  ) : (
    <Note kind={kinds[status]}>{title}</Note>
  )
}
