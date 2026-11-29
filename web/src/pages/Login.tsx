import { useEffect, useState, type FormEvent } from "react"
import { useNavigate, useSearchParams } from "react-router-dom"
import { api, ApiError } from "../api"
import { useAuth } from "../auth"
import { TurningCube } from "../brand/AsCube"
import { takeNext } from "../next"

const GH = (
  <svg width="18" height="18" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
    <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59 .4 .07 .55-.17 .55-.38 0-.19-.01-.82-.01-1.49-2.01 .37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53 .63-.01 1.08 .58 1.23 .82 .72 1.21 1.87 .87 2.33 .66 .07-.52 .28-.87 .51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87 .31-1.59 .82-2.15-.08-.2-.36-1.02 .08-2.12 0 0 .67-.21 2.2 .82 .64-.18 1.32-.27 2-.27 .68 0 1.36 .09 2 .27 1.53-1.04 2.2-.82 2.2-.82 .44 1.1 .16 1.92 .08 2.12 .51 .56 .82 1.27 .82 2.15 0 3.07-1.87 3.75-3.65 3.95 .29 .25 .54 .73 .54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21 .15 .46 .55 .38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
  </svg>
)

export function explain(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 401) return "Wrong username, password or code."
    if (e.status === 429) return `Too many attempts. Try again in ${e.retryAfter ?? 60} s.`
    if (e.status === 503) return "The server is busy. Try again in a moment."
    if (e.status === 404) return "Sign-in is switched off on this address."
    return e.message
  }
  return "Could not reach the server."
}

/**
 * Authenticator apps show a code as "123 456". Cammut accepts exactly six digits, so a space typed or pasted from the app
 * made every sign-in fail. A code made only of digits and spaces is sent as six digits; anything else (a recovery code)
 * is sent as typed, trimmed, and the server cleans it.
 */
export function cleanCode(code: string): string {
  return /^[\d\s]+$/.test(code) ? code.replace(/\s+/g, "") : code.trim()
}

export function Login() {
  const nav = useNavigate()
  const { refresh } = useAuth()
  const [params] = useSearchParams()
  const githubStep = params.get("github") === "1"
  const [methods, setMethods] = useState<{ password: boolean; github: boolean } | null>(null)
  const [methodError, setMethodError] = useState(false)
  const [username, setUsername] = useState("")
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(params.get("error") === "github" ? "GitHub sign-in did not work. Try again or use your password." : "")

  useEffect(() => {
    api.methods().then(setMethods).catch(() => setMethodError(true))
  }, [])

  // GitHub sign-in that needs no code ends here: the server already set the session cookie.
  const githubDone = params.get("github") === "done"
  useEffect(() => {
    if (githubDone) void refresh().then(() => nav(takeNext(), { replace: true }))
  }, [githubDone, refresh, nav])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setError("")
    try {
      if (githubStep) await api.loginGithub(cleanCode(code))
      else await api.login(username, password, cleanCode(code))
      await refresh()
      nav(takeNext(), { replace: true })
    } catch (err) {
      setError(explain(err))
      setCode("")
    } finally {
      setBusy(false)
    }
  }

  const off = methods !== null && !methods.password && !methods.github
  // GitHub-only public mode: no password form at all, just the GitHub button (the code box comes after GitHub confirmed who you are)
  const githubOnly = methods !== null && !methods.password && methods.github && !githubStep
  const github = (
    <a href="/auth/github/start" className="btn primary lg">
      {GH}
      Continue with GitHub
    </a>
  )

  return (
    <div className="cm-entry">
      <main className="card" aria-labelledby="login-title">
        <div className="head">
          <TurningCube size={56} />
          <h1 id="login-title">{githubStep ? "Almost there" : "Sign in to Cammut"}</h1>
        </div>
        <p className="muted">
          {githubStep ? "GitHub confirmed who you are. Enter your authenticator code to finish." : "Use the account you already have."}
        </p>
        {error ? (
          <p className="err" role="alert">
            {error}
          </p>
        ) : null}
        {methodError ? (
          <p className="err" role="alert">
            Could not check how to sign in. Check your connection and reload the page.
          </p>
        ) : methods === null ? (
          <p className="fine" role="status">
            Checking how to sign in…
          </p>
        ) : off ? (
          <div className="note">
            <p>
              <b>Sign-in is switched off on this address.</b> Owner-only access: forward the private console with{" "}
              <code className="mono">ssh -L 7422:127.0.0.1:7422 YOUR_SSH_HOST</code>, then open{" "}
              <code className="mono">http://cammut.localhost:7422/console/</code>.
            </p>
            <p className="mt-2">
              On a public address, sign-in stays off until the server runs with <code className="mono">-public-login</code> or{" "}
              <code className="mono">-public-login-github-only</code>. The setup guide explains when that is safe.
            </p>
          </div>
        ) : githubOnly ? (
          github
        ) : (
          <>
            {methods?.github && !githubStep ? (
              <>
                {github}
                <div className="or">or with your password</div>
              </>
            ) : null}
            <form onSubmit={submit} className="flex flex-col gap-4">
              {githubStep ? null : (
                <>
                  <label className="f">
                    Username
                    <input type="text" name="username" required value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" autoCapitalize="none" spellCheck={false} />
                  </label>
                  <label className="f">
                    Password
                    <input name="password" type="password" required value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
                  </label>
                </>
              )}
              <label className="f">
                Authenticator or recovery code
                <input type="text" name="code" required value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" inputMode="text" autoCapitalize="none" spellCheck={false} aria-describedby="code-hint" />
              </label>
              <p id="code-hint" className="fine -mt-2">
                The six digits from your app (a space in the middle is fine), or one recovery code.
              </p>
              <button type="submit" className={methods?.github && !githubStep ? "btn form" : "btn primary"} aria-disabled={busy} aria-busy={busy}>
                {githubStep ? "Finish sign-in" : "Sign in"}
              </button>
            </form>
          </>
        )}
        {methods !== null && !off ? <p className="fine">Only the owner of this server can continue.</p> : null}
      </main>
    </div>
  )
}
