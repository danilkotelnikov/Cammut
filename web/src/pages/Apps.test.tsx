import { render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

vi.mock("../api", async (orig) => {
  const real = await orig<typeof import("../api")>()
  return {
    ...real,
    api: {
      ...real.api,
      oauth: { clients: vi.fn(), create: vi.fn(), setRedirects: vi.fn(), remove: vi.fn(), removeGrant: vi.fn() },
      colab: {
        status: vi.fn(),
        startAuth: vi.fn(),
        completeAuth: vi.fn(),
        removeAccount: vi.fn(),
        createSession: vi.fn(),
        stopSession: vi.fn(),
      },
    },
  }
})

import { api } from "../api"
import { Apps, parseUris } from "./Apps"

const app = {
  id: "cmc_1234",
  name: "Gemini",
  redirect_uris: ["https://gemini.test/cb"],
  scopes: ["hindsight/recall"],
  created_at: "2026-10-21T10:00:00Z",
  grants: [{ id: 5, created_at: "2026-10-21T10:05:00Z", last_used_at: null }],
}

const emptyColab = {
  pool: { total_accounts: 0, online_accounts: 0, total_ccu_balance: 0, total_burn_hourly: 0, active_sessions: 0 },
  accounts: [],
  sessions: [],
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.oauth.clients).mockResolvedValue([app])
  vi.mocked(api.colab.status).mockResolvedValue(emptyColab)
})

describe("Apps", () => {
  it("lists apps with scopes, addresses and connections but no secret", async () => {
    render(<Apps />)
    expect(await screen.findByText("Gemini")).toBeInTheDocument()
    expect(screen.getByText("hindsight/recall")).toBeInTheDocument()
    expect(screen.getByText("https://gemini.test/cb")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Disconnect Gemini" })).toBeInTheDocument()
    expect(screen.getByText("Connected")).toBeInTheDocument()
    expect(document.body.innerHTML).not.toContain("cms_")
  })

  it("connects a Colab Pro+ account via authorization link and pasted code, and launches or stops runtimes", async () => {
    vi.mocked(api.colab.startAuth).mockResolvedValue({
      auth_url: "https://accounts.google.com/o/oauth2/auth?state=st1",
      state: "st1",
      label: "pro-1",
    })
    vi.mocked(api.colab.completeAuth).mockResolvedValue({
      account: {
        id: "acct1",
        label: "pro-1",
        email: "pro1@example.com",
        status: "online",
        ccu_balance: 450.5,
        burn_rate_hourly: 0,
        assignments_count: 0,
      },
    })
    vi.mocked(api.colab.createSession).mockResolvedValue({
      session: {
        session: "train-h100",
        account_id: "acct1",
        account: "pro-1",
        endpoint: "m-s-h100",
        variant: "GPU",
        accelerator: "H100",
        high_mem: true,
        hardware: "H100 High-RAM",
      },
    })
    vi.mocked(api.colab.stopSession).mockResolvedValue(undefined)

    const user = userEvent.setup()
    render(<Apps />)

    await user.click(await screen.findByRole("button", { name: "Add account" }))
    await user.type(await screen.findByLabelText("Account label (optional)"), "pro-1")
    await user.click(screen.getByRole("button", { name: "Get authorization link" }))

    expect(api.colab.startAuth).toHaveBeenCalledWith("pro-1")
    expect(await screen.findByTestId("colab-auth-url")).toHaveTextContent("https://accounts.google.com/o/oauth2/auth?state=st1")

    vi.mocked(api.colab.status).mockResolvedValue({
      pool: { total_accounts: 1, online_accounts: 1, total_ccu_balance: 450.5, total_burn_hourly: 11.7, active_sessions: 1 },
      accounts: [
        {
          id: "acct1",
          label: "pro-1",
          email: "pro1@example.com",
          status: "online",
          ccu_balance: 450.5,
          burn_rate_hourly: 11.7,
          assignments_count: 1,
        },
      ],
      sessions: [
        {
          session: "train-h100",
          account_id: "acct1",
          account: "pro-1",
          endpoint: "m-s-h100",
          variant: "GPU",
          accelerator: "H100",
          high_mem: true,
          hardware: "H100 High-RAM",
        },
      ],
    })

    await user.type(screen.getByLabelText("Authorization code"), "4/0AeanCode")
    await user.click(screen.getByRole("button", { name: "Connect account" }))

    await waitFor(() =>
      expect(api.colab.completeAuth).toHaveBeenCalledWith({ state: "st1", code: "4/0AeanCode", label: "pro-1" }),
    )
    const colabCard = screen.getByRole("region", { name: "Colab Pro+ CLI" })
    expect(await within(colabCard).findByText(/pro1@example.com/)).toBeInTheDocument()
    expect(within(colabCard).getByText("H100 High-RAM")).toBeInTheDocument()
    expect(document.body.innerHTML).not.toContain("\u00b7")
    expect(document.body.innerHTML).not.toContain("4/0AeanCode")

    await user.click(screen.getByRole("button", { name: "New runtime" }))
    await user.type(await screen.findByLabelText("Session name (optional)"), "eval-g4")
    await user.click(screen.getByRole("button", { name: "Start runtime" }))
    await waitFor(() =>
      expect(api.colab.createSession).toHaveBeenCalledWith({
        session: "eval-g4",
        account: "auto",
        gpu: "G4",
        tpu: undefined,
        high_mem: false,
      }),
    )

    await user.click(screen.getByRole("button", { name: "Stop runtime train-h100" }))
    await waitFor(() => expect(api.colab.stopSession).toHaveBeenCalledWith("train-h100", "acct1"))
  })

  it("shows the client secret once and removes it when the dialog closes", async () => {
    vi.mocked(api.oauth.create).mockResolvedValue({ client: app, client_id: "cmc_new", client_secret: "cms_SECRET" })
    const user = userEvent.setup()
    render(<Apps />)
    await user.click(await screen.findByRole("button", { name: "New app" }))
    await user.type(await screen.findByLabelText("Name"), "Gemini 2")
    await user.type(screen.getByLabelText("Scopes"), "hindsight/recall")
    await user.click(screen.getByRole("button", { name: "Create app" }))
    expect(api.oauth.create).toHaveBeenCalledWith({ name: "Gemini 2", redirect_uris: [], scopes: ["hindsight/recall"] })
    expect(await screen.findByTestId("client-secret")).toHaveTextContent("cms_SECRET")
    await user.click(screen.getByRole("button", { name: "I have saved it" }))
    await waitFor(() => expect(screen.queryByTestId("client-secret")).not.toBeInTheDocument())
    expect(document.body.innerHTML).not.toContain("cms_SECRET")
  })

  it("asks for a scope before calling the server", async () => {
    const user = userEvent.setup()
    render(<Apps />)
    await user.click(await screen.findByRole("button", { name: "New app" }))
    await user.type(await screen.findByLabelText("Name"), "x")
    await user.click(screen.getByRole("button", { name: "Create app" }))
    expect(await screen.findByText("Choose at least one scope.")).toBeInTheDocument()
    expect(api.oauth.create).not.toHaveBeenCalled()
  })

  it("ends one connection", async () => {
    vi.mocked(api.oauth.removeGrant).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Apps />)
    await user.click(await screen.findByRole("button", { name: "Disconnect Gemini" }))
    const dialog = await screen.findByRole("dialog", { name: "Disconnect Gemini?" })
    expect(dialog).toHaveTextContent("The app can no longer use your tools or memory until you approve it again.")
    expect(api.oauth.removeGrant).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole("button", { name: "Disconnect" }))
    await waitFor(() => expect(api.oauth.removeGrant).toHaveBeenCalledWith(5))
    expect(await screen.findByText("Connection ended. The app has to be approved again to reconnect.")).toBeInTheDocument()
  })

  it("splits pasted addresses", () => {
    expect(parseUris("https://a.test/x, https://b.test/y\nhttps://c.test/z")).toEqual(["https://a.test/x", "https://b.test/y", "https://c.test/z"])
  })

  it("removes an app from its menu only after the question that states the consequence", async () => {
    vi.mocked(api.oauth.remove).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Apps />)
    await user.click(await screen.findByRole("button", { name: "More actions for Gemini" }))
    await user.click(screen.getByRole("menuitem", { name: "Remove app" }))
    const dialog = await screen.findByRole("dialog", { name: "Remove Gemini?" })
    expect(api.oauth.remove).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole("button", { name: "Remove app" }))
    await waitFor(() => expect(api.oauth.remove).toHaveBeenCalledWith("cmc_1234"))
  })

  it("edits the redirect addresses from the menu", async () => {
    vi.mocked(api.oauth.setRedirects).mockResolvedValue(undefined)
    const user = userEvent.setup()
    render(<Apps />)
    await user.click(await screen.findByRole("button", { name: "More actions for Gemini" }))
    await user.click(screen.getByRole("menuitem", { name: "Edit addresses" }))
    const box = await screen.findByLabelText("Redirect addresses")
    expect(box).toHaveValue("https://gemini.test/cb")
    await user.type(box, " https://gemini.test/cb2")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.oauth.setRedirects).toHaveBeenCalledWith("cmc_1234", ["https://gemini.test/cb", "https://gemini.test/cb2"]))
  })

  it("says in words when an app has no address and no connection", async () => {
    vi.mocked(api.oauth.clients).mockResolvedValue([{ ...app, redirect_uris: [], grants: [] }])
    render(<Apps />)
    expect(await screen.findByText("None yet")).toBeInTheDocument()
    expect(screen.getByText("Not connected")).toBeInTheDocument()
  })
})
