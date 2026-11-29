import { useState } from "react"
import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { describe, expect, it, vi } from "vitest"
import { Button, Dialog, Hint, Menu, Note, Pick, Scopes, Seg, Status, Switch, TextInput } from "./kit"

describe("kit", () => {
  it("draws a choice list as an own list, never as a native select, and reports the choice", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    function Host() {
      const [v, setV] = useState("")
      return <Pick label="Result" value={v} onChange={(x) => { setV(x); onChange(x) }} options={[{ value: "", label: "All" }, { value: "true", label: "Succeeded" }, { value: "false", label: "Failed" }]} />
    }
    const { container } = render(<Host />)
    expect(container.querySelector("select")).toBeNull()
    const trigger = screen.getByLabelText("Result")
    expect(trigger).toHaveTextContent("All")
    expect(screen.queryByRole("listbox")).toBeNull()
    await user.click(trigger)
    await user.click(screen.getByRole("option", { name: "Failed" }))
    expect(onChange).toHaveBeenCalledWith("false")
    expect(screen.queryByRole("listbox")).toBeNull()
    expect(screen.getByLabelText("Result")).toHaveTextContent("Failed")
    expect(screen.getByLabelText("Result")).toHaveFocus()
  })

  it("works a choice list with the keyboard and closes it on Escape", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Pick label="Kind" value="a" onChange={onChange} options={[{ value: "a", label: "Alpha" }, { value: "b", label: "Beta" }]} />)
    screen.getByLabelText("Kind").focus()
    await user.keyboard("{Enter}")
    expect(screen.getByRole("option", { name: "Alpha" })).toHaveFocus()
    await user.keyboard("{ArrowDown}{Enter}")
    expect(onChange).toHaveBeenCalledWith("b")
    await user.keyboard("{Enter}{Escape}")
    expect(screen.queryByRole("listbox")).toBeNull()
    expect(screen.getByLabelText("Kind")).toHaveFocus()
  })

  it("opens a row menu, runs an entry, and lets Tab walk through the entries", async () => {
    const user = userEvent.setup()
    const test = vi.fn()
    const remove = vi.fn()
    render(
      <>
        <Menu name="github" items={[{ label: "Test connection", onSelect: test }, { label: "Remove", onSelect: remove }]} />
        <button type="button">After</button>
      </>,
    )
    await user.click(screen.getByRole("button", { name: "More actions for github" }))
    expect(screen.getByRole("menuitem", { name: "Test connection" })).toHaveFocus()
    await user.tab()
    expect(screen.getByRole("menuitem", { name: "Remove" })).toHaveFocus()
    await user.keyboard("{Enter}")
    expect(remove).toHaveBeenCalledTimes(1)
    expect(test).not.toHaveBeenCalled()
    expect(screen.queryByRole("menu")).toBeNull()
    await user.click(screen.getByRole("button", { name: "More actions for github" }))
    await user.tab()
    await user.tab()
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull())
    expect(screen.getByRole("button", { name: "After" })).toHaveFocus()
  })

  it("draws a switch with a name and reports the new state", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<Switch checked label="Enable github" onChange={onChange} />)
    const sw = screen.getByRole("switch", { name: "Enable github" })
    expect(sw).toBeChecked()
    await user.click(sw)
    expect(onChange).toHaveBeenCalledWith(false)
  })

  it("shows a state as a dot and a word", () => {
    const { container } = render(<Status kind="ok">Online</Status>)
    expect(container.querySelector(".cm-status .cm-dot.ok")).not.toBeNull()
    expect(screen.getByText("Online")).toBeInTheDocument()
  })

  it("keeps helper text in a hint that opens on request and closes on Escape", async () => {
    const user = userEvent.setup()
    render(<TextInput label="Key header (optional)" value="" onChange={() => {}} hint="Leave it empty for a standard sign-in key." />)
    expect(screen.getByLabelText("Key header (optional)")).toHaveValue("")
    expect(screen.queryByText(/standard sign-in key/)).toBeNull()
    await user.click(screen.getByRole("button", { name: "More about Key header (optional)" }))
    expect(screen.getByRole("note")).toHaveTextContent("Leave it empty for a standard sign-in key.")
    await user.keyboard("{Escape}")
    expect(screen.queryByRole("note")).toBeNull()
  })

  it("names a hint by its own subject", async () => {
    const user = userEvent.setup()
    render(<Hint label="Memory" text="A stored brief proves nothing more." />)
    await user.click(screen.getByRole("button", { name: "More about Memory" }))
    expect(screen.getByRole("note")).toBeInTheDocument()
  })

  it("switches between views as tabs or as option buttons", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    const { rerender } = render(<Seg label="Memory views" tabs value="notes" onChange={onChange} options={[{ value: "notes", label: "Notes" }, { value: "brief", label: "Brief" }]} />)
    expect(screen.getByRole("tab", { name: "Notes" })).toHaveAttribute("aria-selected", "true")
    await user.click(screen.getByRole("tab", { name: "Brief" }))
    expect(onChange).toHaveBeenCalledWith("brief")
    rerender(<Seg label="Choose client" value="codex" onChange={onChange} options={[{ value: "claude", label: "Claude Code" }, { value: "codex", label: "Codex CLI" }]} />)
    expect(screen.getByRole("button", { name: "Codex CLI" })).toHaveAttribute("aria-pressed", "true")
  })

  it("announces an error as an alert and a result as a status", () => {
    render(
      <>
        <Note kind="err">Could not reach the server.</Note>
        <Note kind="ok">Saved.</Note>
      </>,
    )
    expect(screen.getByRole("alert")).toHaveTextContent("Could not reach the server.")
    expect(screen.getByRole("status")).toHaveTextContent("Saved.")
  })

  it("removes the content of a closed dialog, closes on Escape and gives the focus back", async () => {
    const user = userEvent.setup()
    function Host() {
      const [open, setOpen] = useState(false)
      const [value, setValue] = useState("")
      return (
        <>
          <Button onClick={() => setOpen(true)}>Open</Button>
          <Dialog open={open} title="Key for github" onClose={() => setOpen(false)}>
            <p>It is stored encrypted.</p>
            <TextInput label="Value" type="password" value={value} onChange={setValue} />
          </Dialog>
        </>
      )
    }
    render(<Host />)
    expect(screen.queryByRole("dialog")).toBeNull()
    await user.click(screen.getByRole("button", { name: "Open" }))
    expect(screen.getByRole("dialog", { name: "Key for github" })).toBeInTheDocument()
    expect(screen.getByLabelText("Value")).toHaveFocus()
    await user.keyboard("TOPSECRET")
    expect(screen.getByLabelText("Value")).toHaveValue("TOPSECRET")
    // a click on plain text takes the focus off the field; Escape must still close the dialog
    await user.click(screen.getByText("It is stored encrypted."))
    expect(screen.getByLabelText("Value")).not.toHaveFocus()
    await user.keyboard("{Escape}")
    expect(screen.queryByRole("dialog")).toBeNull()
    expect(screen.queryByLabelText("Value")).toBeNull()
    expect(document.querySelector("input[type=password]")).toBeNull()
    expect(screen.getByRole("button", { name: "Open" })).toHaveFocus()
  })

  it("marks a busy button as not pressable", () => {
    render(<Button busy variant="primary">Save</Button>)
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled()
  })

  it("keeps the keyboard inside an open dialog after the focus fell to the page", async () => {
    const user = userEvent.setup()
    render(
      <>
        <button type="button">Behind</button>
        <Dialog open title="Remove github?" onClose={() => {}} footer={<><Button>Cancel</Button><Button variant="primary">Remove</Button></>}>
          <p>Agents lose its tools at once.</p>
        </Dialog>
      </>,
    )
    await user.click(screen.getByText("Agents lose its tools at once."))
    await user.tab()
    expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus()
    await user.tab()
    await user.tab()
    expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus()
    expect(screen.getByRole("button", { name: "Behind" })).not.toHaveFocus()
  })

  it("lets a list inside a dialog take Escape for itself", async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    render(
      <Dialog open title="New token" onClose={onClose}>
        <Pick label="Expires" value="0" onChange={() => {}} options={[{ value: "0", label: "Never" }, { value: "24", label: "24 hours" }]} />
      </Dialog>,
    )
    await user.click(screen.getByLabelText("Expires"))
    expect(screen.getByRole("listbox")).toBeInTheDocument()
    await user.keyboard("{Escape}")
    expect(screen.queryByRole("listbox")).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
    await user.keyboard("{Escape}")
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it("shows a scope once when it is listed twice, and keeps a secret message out of the live region", () => {
    const { container } = render(
      <>
        <Scopes list={["memory/brief", "memory/recall", "memory/brief"]} />
        <Note kind="warn" label="One-time token" quiet>
          cmt_value
        </Note>
      </>,
    )
    expect(container.querySelectorAll(".cm-scope")).toHaveLength(2)
    expect(screen.queryByRole("status")).toBeNull()
    expect(screen.getByLabelText("One-time token")).toHaveTextContent("cmt_value")
  })
})
