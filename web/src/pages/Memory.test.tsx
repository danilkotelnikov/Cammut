import { act, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("../api", async (orig) => {
  const real = await orig<typeof import("../api")>()
  return {
    ...real,
    api: {
      ...real.api,
      memory: {
        projects: vi.fn(),
        notes: vi.fn(),
        brief: vi.fn(),
        status: vi.fn(),
        retract: vi.fn(),
        history: vi.fn(),
        confirm: vi.fn(),
        review: vi.fn(),
        resolveReview: vi.fn(),
        hindsightStatus: vi.fn(),
        hindsightRecall: vi.fn(),
        hindsightRetain: vi.fn(),
      },
      archiveAlerts: vi.fn(),
      library: {
        status: vi.fn(),
        campaign: vi.fn(),
        cards: vi.fn(),
        figures: vi.fn(),
        sim: vi.fn(),
        rerank: vi.fn(),
      },
    },
  }
})

import { api, ApiError, type MemBrief, type MemNote, type MemStatus } from "../api"
import { Memory } from "./Memory"

const note = (over: Partial<MemNote> = {}): MemNote => ({
  id: "01J0000000000000000000000A",
  project: "Cammut",
  kind: "decision",
  epistemic: "inferred",
  title: "Use FTS5",
  body: "because it ships in the driver",
  tags: ["sqlite", "search"],
  status: "active",
  importance: 3,
  source_agent: "mcp:claude-code",
  created_at: "2026-10-11T10:00:00Z",
  updated_at: "2026-10-11T10:00:00Z",
  ...over,
})

const status = (over: Partial<MemStatus> = {}): MemStatus => ({
  projects: 2,
  notes: 41,
  briefs: 2,
  queue: 0,
  failures_24h: 0,
  last_ingest: "0001-01-01T00:00:00Z",
  last_consolidation: "0001-01-01T00:00:00Z",
  ...over,
})

const brief = (over: Partial<MemBrief> = {}): MemBrief => ({
  project: "Cammut",
  version: 7,
  generator: "template",
  stale: false,
  tier: "core",
  tokens: 1480,
  generated_at: "2026-10-11T10:05:00Z",
  body: "# Cammut — brief\n\n## Decisions in force\n- **Use FTS5** — because it ships in the driver (000000a1)\n",
  accounting: { active: 41, full: 20, gist: 3, index: 10, paged: 8 },
  ...over,
})

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.memory.projects).mockResolvedValue([
    { name: "Cammut", notes: 30, last_activity: "2026-10-11T10:00:00Z", brief_version: 7 },
    { name: "Other", notes: 11, last_activity: null, brief_version: 1 },
  ])
  vi.mocked(api.memory.notes).mockResolvedValue([note(), note({ id: "01J0000000000000000000000B", kind: "finding", title: "TEI is heavy", body: "851 MiB", tags: [], source_agent: "mcp:warp" })])
  vi.mocked(api.memory.status).mockResolvedValue(status())
  vi.mocked(api.memory.brief).mockResolvedValue(brief())
  vi.mocked(api.memory.retract).mockResolvedValue(undefined)
  vi.mocked(api.memory.review).mockResolvedValue([])
  vi.mocked(api.memory.resolveReview).mockResolvedValue(undefined)
  vi.mocked(api.memory.hindsightStatus).mockResolvedValue({
    configured: false,
    connected: false,
    source: "",
    bank_id: "",
    banks: [],
    note_count: null,
    tags: [],
  })
  vi.mocked(api.memory.hindsightRecall).mockResolvedValue({
    bank_id: "team-shared",
    source: "mcp",
    mode: "browse",
    total: 0,
    items: [],
  })
  vi.mocked(api.memory.hindsightRetain).mockResolvedValue({ ok: true, bank_id: "team-shared", source: "mcp" })
  vi.mocked(api.archiveAlerts).mockResolvedValue({ segments: 5, recipient_changes: 0, replica_last_run_at: "2026-10-12T01:00:00Z", replica_stale: false, unreplicated: 0 })
  vi.mocked(api.library.status).mockResolvedValue({
    total_cards: 118,
    total_figures: 262,
    active_sim_rules: 4,
    campaigns: ["default"],
    reranker_online: true,
    reranker_model: "cammut-rerank-sort 1.0 (student)",
    tei_online: true,
    tei_model: "BAAI/bge-m3",
  })
  vi.mocked(api.library.campaign).mockResolvedValue({
    campaign: "default",
    total_sources: 118,
    total_figures: 262,
    min_sources_required: 100,
    min_per_concept: 15,
    min_per_archetype: 50,
    concept_counts: { c1_ig: 17, c2_flow: 18 },
    archetype_counts: { plots: 53, renders_3d: 52, schematics_math: 52, facility_bio_art: 52, network_arch: 53 },
    verdict_counts: { rely: 104, "use-with-conditions": 12, reject: 2 },
    mean_posterior_q: 0.871,
    ready: true,
    missing: [],
  })
  vi.mocked(api.library.cards).mockResolvedValue([
    {
      id: "doi:10.1038/s41586-024-07487-w",
      campaign: "default",
      concept: "c2_flow",
      title: "Accurate structure prediction of biomolecular interactions",
      year: 2024,
      venue: "Nature",
      verdict: "rely",
      reason: "Verified full text and SI",
      tree_score: 0.912,
      posterior_q: 0.924,
      chain_tree: { h_to_m: 0.9, m_to_r: 0.9, r_to_fig_si: 0.95, fraud_clean: 1, reproducible: 0.85 },
    },
  ])
  vi.mocked(api.library.figures).mockResolvedValue([
    {
      id: "doi:10.1038/s41586-024-07487-w#Fig.1:network_arch",
      campaign: "default",
      paper_id: "doi:10.1038/s41586-024-07487-w",
      figure_num: "Fig. 1",
      archetype: "network_arch",
      panel_layout: "3-column architecture flow",
      visual_traits: "Pure white ground",
      what_works: "Exact tensor dimension callouts",
      linked_claim: "Pairformer trunk",
    },
  ])
  vi.mocked(api.library.sim).mockResolvedValue([
    {
      id: "sim_01",
      rule_key: "figures.zero-footer",
      domain: "figures",
      root_cause: "Footers cluttered scientific plates",
      directive: "Omit all footers and U+00B7 delimiters.",
      salience: 1,
      validity: 1,
      score: 1,
      status: "active",
      updated_at: "2026-12-07T00:00:00Z",
    },
  ])
})

describe("Memory", () => {
  it("lists supersession suggestions and applies or dismisses them only on a click", async () => {
    vi.mocked(api.memory.review).mockResolvedValue([
      { id: 7, project: "Cammut", cosine: 0.88, note: note({ id: "NEW", title: "Deploy host", body: "runs on beta" }), candidate: note({ id: "OLD", title: "Deploy host", body: "runs on alpha" }) },
    ])
    const user = userEvent.setup()
    render(<Memory />)
    const section = await screen.findByLabelText("Suggested replacements")
    expect(section).toHaveTextContent("runs on beta")
    expect(section).toHaveTextContent("runs on alpha")
    expect(section).toHaveTextContent("0.88")
    expect(api.memory.resolveReview).not.toHaveBeenCalled()
    await user.click(within(section).getByRole("button", { name: "Replace the old note" }))
    await waitFor(() => expect(api.memory.resolveReview).toHaveBeenCalledWith(7, "apply"))
    await user.click(within(await screen.findByLabelText("Suggested replacements")).getByRole("button", { name: "Keep both" }))
    await waitFor(() => expect(api.memory.resolveReview).toHaveBeenCalledWith(7, "dismiss"))
  })

  it("shows no suggestions section when the queue is empty", async () => {
    render(<Memory />)
    await screen.findByText("Use FTS5")
    expect(screen.queryByLabelText("Suggested replacements")).not.toBeInTheDocument()
  })

  it("marks guesses and lets a person confirm them as observed", async () => {
    vi.mocked(api.memory.notes).mockResolvedValue([note({ id: "GUESS", title: "Hiring plan", epistemic: "speculative" }), note({ id: "SEEN", title: "Saw it", epistemic: "observed" })])
    vi.mocked(api.memory.confirm).mockResolvedValue(note({ id: "GUESS", epistemic: "observed" }))
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Hiring plan")
    expect(screen.getByText("speculative")).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "More actions for Saw it" }))
    expect(screen.queryByRole("menuitem", { name: "Confirm as observed" })).toBeNull()
    await user.click(screen.getByRole("button", { name: "More actions for Hiring plan" }))
    await user.click(screen.getByRole("menuitem", { name: "Confirm as observed" }))
    await waitFor(() => expect(api.memory.confirm).toHaveBeenCalledWith("GUESS", "observed"))
    await waitFor(() => expect(vi.mocked(api.memory.notes).mock.calls.length).toBeGreaterThan(1))
  })

  it("shows a note's key and its history, current version first", async () => {
    vi.mocked(api.memory.notes).mockResolvedValue([note({ id: "NEW", kind: "state", key: "cammut.deployed", title: "Cammut deployed", body: "version 0.3.0" })])
    vi.mocked(api.memory.history).mockResolvedValue([
      note({ id: "NEW", kind: "state", key: "cammut.deployed", title: "Cammut deployed", body: "version 0.3.0" }),
      note({ id: "OLD", kind: "state", key: "cammut.deployed", title: "Cammut deployed", body: "version 0.2.0", status: "superseded" }),
    ])
    const user = userEvent.setup()
    render(<Memory />)
    expect(await screen.findByText("cammut.deployed")).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "More actions for Cammut deployed" }))
    await user.click(screen.getByRole("menuitem", { name: "History" }))
    const panel = await screen.findByLabelText("History of cammut.deployed")
    expect(vi.mocked(api.memory.history)).toHaveBeenCalledWith("Cammut", "cammut.deployed")
    expect(panel).toHaveTextContent("version 0.3.0")
    expect(panel).toHaveTextContent("version 0.2.0")
    expect(panel).toHaveTextContent("Superseded")
  })

  it("lists the projects, the notes of the first one and the status strip", async () => {
    render(<Memory />)
    expect(await screen.findByText("Use FTS5")).toBeInTheDocument()
    expect(screen.getByText("TEI is heavy")).toBeInTheDocument()
    expect(screen.getByText("mcp:warp")).toBeInTheDocument()
    expect(document.querySelector("select")).toBeNull()
    expect(vi.mocked(api.memory.notes).mock.calls[0][0]).toMatchObject({ project: "Cammut" })
    await userEvent.setup().click(screen.getByLabelText("Project"))
    expect(screen.getByRole("option", { name: "Other" })).toBeInTheDocument()
    const strip = screen.getByLabelText("Memory status")
    expect(strip).toHaveTextContent("41 notes")
  })

  it("filters by kind and by search text, asking the server", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Use FTS5")
    await user.click(screen.getByLabelText("Kind"))
    await user.click(screen.getByRole("option", { name: "finding" }))
    await waitFor(() => expect(vi.mocked(api.memory.notes).mock.calls.at(-1)![0]).toMatchObject({ project: "Cammut", kind: "finding" }))
    await user.type(screen.getByLabelText("Search"), "driver")
    await user.click(screen.getByRole("button", { name: "Apply" }))
    await waitFor(() => expect(vi.mocked(api.memory.notes).mock.calls.at(-1)![0]).toMatchObject({ kind: "finding", q: "driver" }))
  })

  it("expands a note to its body and tags", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Use FTS5")
    expect(screen.queryByText("because it ships in the driver")).not.toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Show Use FTS5" }))
    expect(await screen.findByText("because it ships in the driver")).toBeInTheDocument()
    expect(screen.getByText("sqlite")).toBeInTheDocument()
  })

  it("retracts only after the confirmation, then reloads", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Use FTS5")
    await user.click(screen.getByRole("button", { name: "More actions for Use FTS5" }))
    await user.click(screen.getByRole("menuitem", { name: "Retract" }))
    expect(api.memory.retract).not.toHaveBeenCalled()
    await user.click(await screen.findByRole("button", { name: "Retract note" }))
    await waitFor(() => expect(api.memory.retract).toHaveBeenCalledWith("01J0000000000000000000000A"))
    await waitFor(() => expect(vi.mocked(api.memory.notes).mock.calls.length).toBeGreaterThan(1))
  })

  it("cancelling the confirmation retracts nothing", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Use FTS5")
    await user.click(screen.getByRole("button", { name: "More actions for Use FTS5" }))
    await user.click(screen.getByRole("menuitem", { name: "Retract" }))
    await user.click(await screen.findByRole("button", { name: "Cancel" }))
    expect(api.memory.retract).not.toHaveBeenCalled()
  })

  it("shows the brief as preformatted text with its accounting", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByText("Use FTS5")
    await user.click(screen.getByRole("tab", { name: "Briefs" }))
    const pre = await screen.findByText(/## Decisions in force/)
    expect(pre.tagName).toBe("PRE")
    expect(pre).toHaveTextContent("(000000a1)")
    expect(screen.getByText(/version 7/)).toBeInTheDocument()
    expect(screen.getByText(/41 active = 20 full \+ 3 gist \+ 10 index \+ 8 paged/)).toBeInTheDocument()
  })

  it("says which pages the last session was sent and which not", async () => {
    vi.mocked(api.memory.status).mockResolvedValue(
      status({ delivery: { agent: "mcp:claude-code", last_session: "s1", at: "2026-10-11T10:06:00Z", brief_version: 7, delivered: ["core", "p-key-files-2"], not_delivered: ["p-key-files-1"] } }),
    )
    const user = userEvent.setup()
    render(<Memory />)
    const panel = await screen.findByLabelText("Delivery")
    expect(panel).toHaveTextContent("mcp:claude-code")
    expect(within(panel).getByText("core")).toBeInTheDocument()
    expect(within(panel).getByText("p-key-files-2")).toBeInTheDocument()
    expect(within(panel).getByText(/not recorded/i)).toBeInTheDocument()
    expect(within(panel).getByText("p-key-files-1")).toBeInTheDocument()
    await user.click(within(panel).getByRole("button", { name: "More about the last brief read" }))
    expect(within(panel).getByRole("note")).toHaveTextContent(/server recorded.*not confirm/i)
  })

  it("marks the status card for archive alerts, and hides the archive line when there is no archive", async () => {
    vi.mocked(api.archiveAlerts).mockResolvedValue({ segments: 9, recipient_changes: 1, replica_last_run_at: null, replica_stale: true, unreplicated: 4 })
    const { unmount } = render(<Memory />)
    const strip = await screen.findByLabelText("Memory status")
    await waitFor(() => expect(strip).toHaveAttribute("data-alert", "true"))
    expect(await screen.findByText(/recipient set changed for 1 project/i)).toBeInTheDocument()
    expect(screen.getByText(/replica is missing or older than 36 h/i)).toBeInTheDocument()
    unmount()
    vi.mocked(api.archiveAlerts).mockRejectedValue(new ApiError(404, "not found"))
    vi.mocked(api.memory.status).mockResolvedValue(status())
    render(<Memory />)
    await screen.findByText("Use FTS5")
    expect(screen.queryByText(/archive/i)).not.toBeInTheDocument()
    expect(screen.getByLabelText("Memory status")).toHaveAttribute("data-alert", "false")
  })

  it("explains an unreachable server instead of showing an empty list", async () => {
    vi.mocked(api.memory.projects).mockRejectedValue(new ApiError(0, "Could not reach the server."))
    render(<Memory />)
    expect(await screen.findByText("Could not reach the server.")).toBeInTheDocument()
  })

  it("has a useful empty state before any agent has written a note", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    render(<Memory />)
    expect(await screen.findByText(/Agents save notes with memory_remember and memory_handoff/)).toBeInTheDocument()
  })

  it("loads the status strip when the note store has no projects", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    vi.mocked(api.memory.status).mockResolvedValue(status({ projects: 0, notes: 0, briefs: 0 }))
    render(<Memory />)
    expect(await screen.findByText(/Agents save notes with memory_remember and memory_handoff/)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByLabelText("Memory status")).toHaveTextContent("0 notes, 0 briefs"))
    expect(screen.getByLabelText("Memory status")).not.toHaveTextContent("Loading")
    expect(api.memory.status).toHaveBeenCalled()
  })

  it("shows a brief empty state when no project exists", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    const user = userEvent.setup()
    render(<Memory />)
    expect(await screen.findByText(/Agents save notes with memory_remember and memory_handoff/)).toBeInTheDocument()
    await user.click(screen.getByRole("tab", { name: "Briefs" }))
    expect(screen.queryByText(/Agents save notes with memory_remember and memory_handoff/)).not.toBeInTheDocument()
    expect(screen.getByText(/No brief yet/)).toBeInTheDocument()
  })

  it("does not overwrite a new project's notes or status with an earlier response", async () => {
    let oldNotes!: (value: MemNote[]) => void
    let oldStatus!: (value: MemStatus) => void
    vi.mocked(api.memory.notes).mockImplementation(({ project }) => project === "Cammut"
      ? new Promise((resolve) => { oldNotes = resolve })
      : Promise.resolve([note({ project: "Other", title: "Other project's decision" })]))
    vi.mocked(api.memory.status).mockImplementation((project) => project === "Cammut"
      ? new Promise((resolve) => { oldStatus = resolve })
      : Promise.resolve(status({ notes: 11 })))
    const user = userEvent.setup()
    render(<Memory />)
    await waitFor(() => expect(screen.getByLabelText("Project")).toHaveTextContent("Cammut"))
    await waitFor(() => expect(api.memory.notes).toHaveBeenCalled())
    await user.click(screen.getByLabelText("Project"))
    await user.click(screen.getByRole("option", { name: "Other" }))
    await screen.findByText("Other project's decision")
    await act(async () => { oldNotes([note()]); oldStatus(status()) })
    expect(screen.queryByText("Use FTS5")).not.toBeInTheDocument()
    expect(screen.getByLabelText("Memory status")).toHaveTextContent("11 notes")
  })

  it("shows the state of a note as a dot and a word, and never a middle dot", async () => {
    vi.mocked(api.memory.notes).mockResolvedValue([note(), note({ id: "R", title: "Old way", status: "retracted" })])
    vi.mocked(api.memory.status).mockResolvedValue(status({ delivery: { agent: "mcp:claude-code", last_session: "s1", at: "2026-10-11T10:06:00Z", brief_version: 7, delivered: ["core"], not_delivered: [] } }))
    render(<Memory />)
    await screen.findByText("Use FTS5")
    expect(screen.getByText("Active")).toBeInTheDocument()
    expect(screen.getByText("Retracted")).toBeInTheDocument()
    await waitFor(() => expect(screen.getByLabelText("Memory status")).toHaveTextContent("41 notes, 2 briefs"))
    expect(document.body.textContent).not.toContain(String.fromCharCode(0xb7))
    expect(screen.queryByRole("button", { name: "More actions for Old way" })).toBeNull()
  })

  it("auto-selects Hindsight when Cammut notes are empty and Hindsight is connected", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    vi.mocked(api.memory.hindsightStatus).mockResolvedValue({
      configured: true,
      connected: true,
      source: "mcp",
      upstream: "hindsight",
      bank_id: "team-shared",
      banks: ["team-shared", "research"],
      note_count: 93406,
      tags: [
        { tag: "project:default", count: 35580 },
        { tag: "lesson:arc-ui", count: 14 },
      ],
    })
    vi.mocked(api.memory.hindsightRecall).mockResolvedValue({
      bank_id: "team-shared",
      source: "mcp",
      mode: "browse",
      total: 93406,
      items: [
        {
          id: "hs-1",
          text: "Verified C2 cream console palette and kit.tsx rules for Cammut.",
          date: "2026-11-29T00:00:00+00:00",
          type: "observation",
          score: 0.96,
          tags: ["project:default", "lesson:arc-ui"],
          context: "cammut-console",
        },
      ],
    })

    const user = userEvent.setup()
    render(<Memory />)
    expect(await screen.findByText(/Verified C2 cream console palette/)).toBeInTheDocument()
    expect(screen.getByRole("tab", { name: "Hindsight" })).toHaveAttribute("aria-selected", "true")
    expect(screen.getByLabelText("Hindsight status")).toHaveTextContent("team-shared")
    expect(screen.getByLabelText("Hindsight status")).toHaveTextContent("93,406")
    expect(document.querySelector("select")).toBeNull()
    expect(document.body.textContent).not.toContain(String.fromCharCode(0xb7))

    // Expand memory row and verify full details + ID
    await user.click(screen.getByRole("button", { name: "Show memory hs-1" }))
    expect(screen.getByText(/ID: hs-1/)).toBeInTheDocument()
    expect(screen.getByText(/Context: cammut-console/)).toBeInTheDocument()

    // Filter by tag chip + budget + semantic query
    await user.click(screen.getByRole("button", { name: "lesson:arc-ui" }))
    await user.click(screen.getByRole("combobox", { name: "Budget" }))
    await user.click(screen.getByRole("option", { name: "High (deep)" }))
    await user.type(screen.getByLabelText("Semantic search"), "palette rules")
    await user.click(screen.getByRole("button", { name: "Search" }))
    await waitFor(() =>
      expect(api.memory.hindsightRecall).toHaveBeenLastCalledWith(
        expect.objectContaining({
          query: "palette rules",
          budget: "high",
          tags: ["lesson:arc-ui"],
          bank_id: "team-shared",
        }),
        expect.anything(),
      ),
    )
  })

  it("saves a new memory to Hindsight via the Save memory dialog", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    vi.mocked(api.memory.hindsightStatus).mockResolvedValue({
      configured: true,
      connected: true,
      source: "mcp",
      upstream: "hindsight",
      bank_id: "team-shared",
      banks: ["team-shared"],
      note_count: 10,
      tags: [],
    })
    vi.mocked(api.memory.hindsightRetain).mockResolvedValue({ ok: true, bank_id: "team-shared", source: "mcp" })

    const user = userEvent.setup()
    render(<Memory />)
    await user.click(await screen.findByRole("button", { name: /Save memory/i }))
    const dlg = screen.getByRole("dialog", { name: "Save memory" })
    await user.type(within(dlg).getByLabelText("Memory content"), "Keep kit.tsx native with zero HeroUI.")
    await user.click(within(dlg).getByRole("button", { name: "Save memory" }))
    await waitFor(() =>
      expect(api.memory.hindsightRetain).toHaveBeenCalledWith(
        expect.objectContaining({
          content: "Keep kit.tsx native with zero HeroUI.",
          context: "cammut-console",
          tags: ["project:default"],
          bank_id: "team-shared",
        }),
      ),
    )
    expect(await screen.findByText(/Saved memory to Hindsight bank team-shared/)).toBeInTheDocument()
  })

  it("cancels pending search debounce on immediate submit so recall does not fire twice", async () => {
    vi.mocked(api.memory.projects).mockResolvedValue([])
    vi.mocked(api.memory.hindsightStatus).mockResolvedValue({
      configured: true,
      connected: true,
      source: "mcp",
      upstream: "hindsight",
      bank_id: "team-shared",
      banks: ["team-shared"],
      note_count: 5,
      tags: [],
    })
    const user = userEvent.setup()
    render(<Memory />)
    await screen.findByLabelText("Semantic search")
    // Wait for initial browse load to finish
    await waitFor(() => expect(api.memory.hindsightRecall).toHaveBeenCalledTimes(1))
    vi.mocked(api.memory.hindsightRecall).mockClear()

    await user.type(screen.getByLabelText("Semantic search"), "cammut{Enter}")
    await new Promise((r) => setTimeout(r, 300))
    expect(api.memory.hindsightRecall).toHaveBeenCalledTimes(1)
    expect(api.memory.hindsightRecall).toHaveBeenCalledWith(
      expect.objectContaining({ query: "cammut" }),
      expect.anything(),
    )
  })

  it("renders Library-1M cards, distilled figures, Cammuteur-R1 ONNX status, and CRSI SIM rules", async () => {
    const user = userEvent.setup()
    render(<Memory />)
    await user.click(await screen.findByRole("tab", { name: "Library-1M & SIM" }))
    expect(await screen.findByText(/118 reading cards, 262 distilled figures, 4 active CRSI SIM rules/)).toBeInTheDocument()
    expect(screen.getByText("ONNX online")).toBeInTheDocument()
    expect(screen.getByText("Campaign gate ready")).toBeInTheDocument()
    expect(screen.getByText("Accurate structure prediction of biomolecular interactions")).toBeInTheDocument()
    expect(screen.getByText("Exact tensor dimension callouts")).toBeInTheDocument()
    expect(screen.getByText("Omit all footers and U+00B7 delimiters.")).toBeInTheDocument()
  })
})
