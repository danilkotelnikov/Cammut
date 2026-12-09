import { useEffect, useMemo, useState, type ReactNode } from "react"
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom"
import { useAuth } from "../auth"
import { AsCube } from "../brand/AsCube"
import { Button } from "../kit"
import { toggleTheme, currentTheme } from "../theme"
import { CommandPalette, type Command } from "./CommandPalette"
import { AppsIcon, BotIcon, KeyIcon, ListIcon, LogoutIcon, MemoryIcon, MenuIcon, MoonIcon, PlugIcon, SearchIcon, ServerIcon, ShuffleIcon, SunIcon } from "./icons"

const links: { to: string; label: string; icon: ReactNode }[] = [
  { to: "/servers", label: "Servers", icon: <ServerIcon /> },
  { to: "/tokens", label: "Tokens", icon: <KeyIcon /> },
  { to: "/memory", label: "Memory", icon: <MemoryIcon /> },
  { to: "/agentrun", label: "AgentRun", icon: <BotIcon /> },
  { to: "/apps", label: "Apps", icon: <AppsIcon /> },
  { to: "/llm", label: "LLM", icon: <ShuffleIcon /> },
  { to: "/agent-setup", label: "Agent setup", icon: <PlugIcon /> },
  { to: "/audit", label: "Audit", icon: <ListIcon /> },
]

function useTheme() {
  const [theme, setT] = useState(currentTheme())
  useEffect(() => {
    const on = () => setT(currentTheme())
    window.addEventListener("cammut-theme", on)
    return () => window.removeEventListener("cammut-theme", on)
  }, [])
  return theme
}

function NavItems({ onPick }: { onPick?: () => void }) {
  return (
    <nav aria-label="Main" className="cm-nav">
      {links.map((l) => (
        <NavLink key={l.to} to={l.to} onClick={onPick}>
          {l.icon}
          {l.label}
        </NavLink>
      ))}
    </nav>
  )
}

function Brand() {
  return (
    <span className="cm-brand">
      <AsCube size={28} />
      Cammut
    </span>
  )
}

// The frame of the console: a flat side bar and the page on cream paper. Under 900 px the side bar becomes a top bar
// with a menu. The moving picture and the palette commands of the earlier look are not shown; their code is kept in Scene.tsx.
export function Layout() {
  const { user, logout } = useAuth()
  const nav = useNavigate()
  const loc = useLocation()
  const theme = useTheme()
  const [palette, setPalette] = useState(false)
  const [menu, setMenu] = useState(false)

  useEffect(() => setMenu(false), [loc.pathname])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        setPalette((p) => !p)
      }
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])

  const commands = useMemo<Command[]>(
    () => [
      ...links.map((l) => ({ id: "go-" + l.to.slice(1), label: l.label, hint: "Go to", icon: l.icon, run: () => nav(l.to) })),
      { id: "theme", label: theme === "dark" ? "Switch to light theme" : "Switch to dark theme", hint: "Appearance", icon: theme === "dark" ? <SunIcon /> : <MoonIcon />, run: toggleTheme },
      { id: "logout", label: "Sign out", hint: "Account", icon: <LogoutIcon />, run: () => void logout() },
    ],
    [nav, theme, logout],
  )

  const themeButton = (
    <button type="button" onClick={toggleTheme} className="cm-navbtn">
      {theme === "dark" ? <SunIcon /> : <MoonIcon />}
      {theme === "dark" ? "Light theme" : "Dark theme"}
    </button>
  )
  const userRow = (
    <div className="cm-user">
      <span className="name" title={user?.username}>
        {user?.username}
      </span>
      <Button size="sm" variant="ghost" onClick={() => void logout()}>
        <LogoutIcon />
        Sign out
      </Button>
    </div>
  )

  return (
    <>
      <a
        className="cm-skip"
        href="#main"
        onClick={(e) => {
          e.preventDefault()
          document.getElementById("main")?.focus()
        }}
      >
        Skip to the page
      </a>
      <div className="cm-app">
        <aside className="cm-side">
          <Brand />
          <button type="button" onClick={() => setPalette(true)} className="cm-search" aria-label="Open the command list">
            <SearchIcon />
            <span>Search</span>
            <kbd className="cm-kbd">Ctrl</kbd>
            <kbd className="cm-kbd">K</kbd>
          </button>
          <NavItems />
          <div className="cm-foot">
            {themeButton}
            {userRow}
          </div>
        </aside>

        <div className="cm-main">
          <header className="cm-top">
            <Brand />
            <span>
              <Button icon variant="ghost" onClick={() => setPalette(true)} aria-label="Open the command list">
                <SearchIcon />
              </Button>
              <Button icon variant="ghost" onClick={() => setMenu((m) => !m)} aria-expanded={menu} aria-controls="mobile-menu" aria-label="Menu">
                <MenuIcon />
              </Button>
            </span>
          </header>
          {menu ? (
            <div id="mobile-menu" className="cm-drawer">
              <NavItems onPick={() => setMenu(false)} />
              {themeButton}
              {userRow}
            </div>
          ) : null}
          <main className="cm-page" id="main" tabIndex={-1}>
            <Outlet />
          </main>
        </div>
      </div>
      <CommandPalette open={palette} commands={commands} onClose={() => setPalette(false)} />
    </>
  )
}
