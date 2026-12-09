import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("../api", async (orig) => {
  const real = await orig<typeof import("../api")>()
  return {
    ...real,
    api: {
      ...real.api,
      upstreams: { list: vi.fn(), add: vi.fn(), patch: vi.fn(), remove: vi.fn(), test: vi.fn() },
      secrets: { list: vi.fn(), put: vi.fn(), remove: vi.fn() },
    },
  }
})

import { api } from "../api"
import { Servers } from "./Servers"

const gh = {
  name: "github",
  url: "https://x.example/mcp",
  bearer_env: "",
  bearer_secret: "GITHUB_PAT",
  auth_header: "",
  secret_set: false,
  enabled: true,
  status: "unreachable" as const,
  tools: 0,
  last_error: "401",
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.upstreams.list).mockResolvedValue([gh])
})

describe("Servers", () => {
  it("lists upstreams with their status and secret state", async () => {
    render(<Servers />)
    expect(await screen.findByText("github")).toBeInTheDocument()
    expect(screen.getByText("Offline")).toBeInTheDocument()
    expect(screen.getByText("401")).toBeInTheDocument()
    expect(screen.getByText("GITHUB_PAT")).toBeInTheDocument()
    expect(screen.getByText("Not set")).toBeInTheDocument()
    expect(document.querySelector("select")).toBeNull()
  })

  it("keeps a typed secret out of the DOM once the dialog is closed, and never sends it without Save", async () => {
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit key" }))
    await user.type(await screen.findByLabelText("Value"), "github_pat_SUPERSECRET")
    expect(screen.getByLabelText("Value")).toHaveValue("github_pat_SUPERSECRET")
    await user.click(screen.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByLabelText("Value")).not.toBeInTheDocument())
    expect(document.body.innerHTML).not.toContain("SUPERSECRET")
    expect(api.secrets.put).not.toHaveBeenCalled()
  })

  it("saves a secret under its name and shows only a confirmation, never the value", async () => {
    vi.mocked(api.secrets.put).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit key" }))
    await user.type(await screen.findByLabelText("Value"), "github_pat_SUPERSECRET")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.secrets.put).toHaveBeenCalledWith("GITHUB_PAT", "github_pat_SUPERSECRET", { purpose: "mcp-upstream-bearer", hosts: ["x.example"] }))
    expect(await screen.findByText("Secret GITHUB_PAT saved for github.")).toBeInTheDocument()
    expect(document.body.innerHTML).not.toContain("SUPERSECRET")
  })

  it("turns a failed save into a readable message and keeps the dialog usable", async () => {
    const { ApiError } = await import("../api")
    vi.mocked(api.secrets.put).mockRejectedValue(new ApiError(400, "invalid input: secret names look like GITHUB_PAT"))
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit key" }))
    await user.type(await screen.findByLabelText("Value"), "x")
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText(/secret names look like GITHUB_PAT/)).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled()
  })

  it("shows an empty state and survives the API being unreachable", async () => {
    const { ApiError } = await import("../api")
    vi.mocked(api.upstreams.list).mockRejectedValue(new ApiError(0, "Could not reach the server."))
    render(<Servers />)
    expect(await screen.findByText("Could not reach the server.")).toBeInTheDocument()
  })

  it("forgets a secret typed into Add server when that dialog is cancelled and reopened", async () => {
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "Add server" }))
    await user.type(await screen.findByLabelText("Secret value (optional)"), "github_pat_SUPERSECRET")
    await user.click(screen.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByLabelText("Secret value (optional)")).not.toBeInTheDocument())
    await user.click(screen.getByRole("button", { name: "Add server" }))
    expect(await screen.findByLabelText("Secret value (optional)")).toHaveValue("")
  })

  it("the Composio preset names the secret and sends the key in x-api-key", async () => {
    vi.mocked(api.upstreams.add).mockResolvedValue({ name: "composio" })
    vi.mocked(api.secrets.put).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "Add server" }))
    await user.click(await screen.findByRole("button", { name: "Composio" }))
    expect(screen.getByLabelText("Key header (optional)")).toHaveValue("x-api-key")
    const addr = screen.getByLabelText(/Address/)
    await user.type(addr, "abc123?user_id=u1")
    await user.type(screen.getByLabelText("Secret value (optional)"), "ck_test")
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add server" }))
    await waitFor(() =>
      expect(api.upstreams.add).toHaveBeenCalledWith({
        name: "composio",
        url: "https://backend.composio.dev/v3/mcp/abc123?user_id=u1",
        bearer_secret: "COMPOSIO_API_KEY",
        auth_header: "x-api-key",
      }),
    )
    expect(api.secrets.put).toHaveBeenCalledWith("COMPOSIO_API_KEY", "ck_test", expect.objectContaining({ purpose: "mcp-upstream-bearer" }))
  })

  it("edits the key header of an existing server from the secret dialog", async () => {
    vi.mocked(api.upstreams.patch).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit key" }))
    await user.type(await screen.findByLabelText("Key header (optional)"), "x-api-key")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.upstreams.patch).toHaveBeenCalledWith("github", { auth_header: "x-api-key" }))
    expect(api.secrets.put).not.toHaveBeenCalled()
    expect(await screen.findByText("Key header saved for github.")).toBeInTheDocument()
  })

  it("switches a server off with its switch", async () => {
    vi.mocked(api.upstreams.patch).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("switch", { name: "Enable github" }))
    await waitFor(() => expect(api.upstreams.patch).toHaveBeenCalledWith("github", { enabled: false }))
  })

  it("tests a connection from the row menu and says the result in words", async () => {
    vi.mocked(api.upstreams.test).mockResolvedValue({ ok: true, tools: ["a", "b"], millis: 120, error: "" })
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Test connection" }))
    expect(await screen.findByText("github: connected, 2 tools in 120 ms.")).toBeInTheDocument()
  })

  it("removes a server only after the question that states the consequence", async () => {
    vi.mocked(api.upstreams.remove).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Remove" }))
    const dialog = await screen.findByRole("dialog", { name: "Remove github?" })
    expect(dialog).toHaveTextContent("Agents lose its tools at once. Its stored secret is kept.")
    expect(api.upstreams.remove).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole("button", { name: "Remove" }))
    await waitFor(() => expect(api.upstreams.remove).toHaveBeenCalledWith("github"))
    expect(await screen.findByText("github removed.")).toBeInTheDocument()
  })

  it("has one main button on the page and an invitation when the list is empty", async () => {
    vi.mocked(api.upstreams.list).mockResolvedValue([])
    render(<Servers />)
    expect(await screen.findByText("Add your first server, for example GitHub.")).toBeInTheDocument()
    expect(document.querySelectorAll(".cm-btn.primary")).toHaveLength(1)
  })

  it("shows Checking on the row while a connection test runs", async () => {
    let finish!: (r: { ok: boolean; tools: string[]; millis: number; error: string }) => void
    vi.mocked(api.upstreams.test).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "More actions for github" }))
    await user.click(screen.getByRole("menuitem", { name: "Test connection" }))
    expect(await screen.findByText("Checking")).toBeInTheDocument()
    finish({ ok: false, tools: [], millis: 0, error: "refused" })
    expect(await screen.findByText("github: refused")).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText("Checking")).toBeNull())
  })

  it("offers the AgentRun Cloud preset pointing to api.agentrun.ai/v2/mcp", async () => {
    vi.mocked(api.upstreams.add).mockResolvedValue({ name: "agentrun" })
    const user = userEvent.setup()
    render(<Servers />)
    await user.click(await screen.findByRole("button", { name: "Add server" }))
    await user.click(await screen.findByRole("button", { name: "AgentRun Cloud" }))
    expect(screen.getByLabelText("Name")).toHaveValue("agentrun")
    expect(screen.getByLabelText(/Address/)).toHaveValue("https://api.agentrun.ai/v2/mcp")
    expect(screen.getByLabelText("Secret name (optional)")).toHaveValue("AGENTRUN_API_KEY")
    expect(screen.getByLabelText("Key header (optional)")).toHaveValue("")
  })

  it("renders built-in upstreams as immutable with Test connection and offers Arc Crawler and ArXloit presets", async () => {
    vi.mocked(api.upstreams.list).mockResolvedValue([
      gh,
      {
        name: "library",
        url: "in-process (library/*)",
        bearer_env: "",
        bearer_secret: "",
        auth_header: "",
        secret_set: false,
        enabled: true,
        builtin: true,
        status: "ok",
        tools: 8,
        last_error: "",
      },
    ])
    const user = userEvent.setup()
    render(<Servers />)
    expect(await screen.findByText("library")).toBeInTheDocument()
    expect(screen.getByText("Built-in")).toBeInTheDocument()
    expect(screen.getByText("Always on")).toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "More actions for library" }))
    expect(screen.getByRole("menuitem", { name: "Test connection" })).toBeInTheDocument()
    expect(screen.queryByRole("menuitem", { name: "Remove" })).toBeNull()

    await user.click(screen.getByRole("button", { name: "Add server" }))
    await user.click(await screen.findByRole("button", { name: "Arc Crawler" }))
    expect(screen.getByLabelText("Name")).toHaveValue("arc-crawler")
    expect(screen.getByLabelText(/Address/)).toHaveValue("http://127.0.0.1:8766/mcp")
    expect(screen.getByLabelText("Secret name (optional)")).toHaveValue("ARC_CRAWLER_UPSTREAM_KEY")
    await user.click(screen.getByRole("button", { name: "ArXloit" }))
    expect(screen.getByLabelText("Name")).toHaveValue("arxloit")
    expect(screen.getByLabelText(/Address/)).toHaveValue("http://127.0.0.1:8767/mcp")
  })
})
