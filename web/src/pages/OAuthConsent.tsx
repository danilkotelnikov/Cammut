import { useEffect, useState } from "react"
import { useSearchParams } from "react-router-dom"
import { api, ApiError, type OAuthRequest } from "../api"
import { Banner } from "../components/Banner"
import { PlusIcon } from "../components/icons"
import { AsCube } from "../brand/AsCube"
import { Button } from "../kit"

/** The owner answers an app's request to connect. The app's one-time code travels only in the address this page sends the browser to. */
export function OAuthConsent() {
  const [params] = useSearchParams()
  const req = params.get("req") ?? ""
  const [info, setInfo] = useState<OAuthRequest | null>(null)
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!req) return setError("This page needs a connection request. Start again from the app.")
    api.oauth
      .request(req)
      .then(setInfo)
      .catch((e) => setError(e instanceof ApiError && e.status === 404 ? "This request has expired or was already answered. Start again from the app." : "Could not load the request."))
  }, [req])

  async function answer(yes: boolean) {
    setBusy(true)
    try {
      const r = yes ? await api.oauth.approve(req) : await api.oauth.deny(req)
      window.location.assign(r.redirect)
    } catch {
      setError("Could not send the answer. Start again from the app.")
      setBusy(false)
    }
  }

  return (
    <main className="cm-solo">
      <div className="cm-card">
        <div className="cm-pair">
          <span className="cube">
            <AsCube size={44} title="Cammut" />
          </span>
          {info ? (
            <>
              <PlusIcon />
              <span className="cm-tile lg" aria-hidden="true">
                {info.client_name.slice(0, 1).toUpperCase()}
              </span>
            </>
          ) : null}
        </div>
        {info ? (
          <h1>
            <span>{info.client_name}</span> wants to use your tools and memory
          </h1>
        ) : (
          <h1>Connect an app</h1>
        )}
        {error ? <Banner title={error} /> : null}
        {info ? (
          <>
            <p className="cm-muted">
              It will send you back to <span className="mono">{info.redirect_host}</span> after you answer.
            </p>
            <div>
              <p className="cm-small cm-muted cm-gap">It will be allowed to use</p>
              <ul className="cm-list2 mono">
                {info.scopes.map((s) => (
                  <li key={s}>{s}</li>
                ))}
              </ul>
            </div>
            <p className="cm-small cm-muted">The connection stays until you end it on the Apps page. You will not be asked to sign in again.</p>
            <div className="cm-two">
              <Button size="lg" disabled={busy} onClick={() => void answer(false)}>
                Deny
              </Button>
              <Button size="lg" variant="primary" busy={busy} onClick={() => void answer(true)}>
                Allow
              </Button>
            </div>
          </>
        ) : null}
      </div>
    </main>
  )
}
