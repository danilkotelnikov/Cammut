import { useCallback, useEffect, useState, type FormEvent } from "react"
import {
  api,
  ApiError,
  type LibraryCampaign,
  type LibraryCard,
  type LibraryFigure,
  type LibraryRerankResp,
  type LibrarySimEntry,
  type LibraryStatus,
} from "../api"
import { Banner } from "../components/Banner"
import { Button, Pick, Status, Tag, TextInput } from "../kit"

const msg = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong.")

const archetypeOptions = [
  { value: "", label: "All archetypes" },
  { value: "plots", label: "plots" },
  { value: "renders_3d", label: "renders_3d" },
  { value: "schematics_math", label: "schematics_math" },
  { value: "facility_bio_art", label: "facility_bio_art" },
  { value: "network_arch", label: "network_arch" },
]

export function LibraryPanel() {
  const [st, setSt] = useState<LibraryStatus | null>(null)
  const [campName, setCampName] = useState("default")
  const [camp, setCamp] = useState<LibraryCampaign | null>(null)
  const [cards, setCards] = useState<LibraryCard[]>([])
  const [figs, setFigs] = useState<LibraryFigure[]>([])
  const [sim, setSim] = useState<LibrarySimEntry[]>([])
  const [arch, setArch] = useState("")
  const [query, setQuery] = useState("")
  const [rerank, setRerank] = useState<LibraryRerankResp | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  const load = useCallback(async () => {
    if (typeof api.library?.status !== "function") return
    try {
      const [s, c, cd, fg, sm] = await Promise.all([
        api.library.status(),
        api.library.campaign(campName),
        api.library.cards({ campaign: campName, limit: 30 }),
        api.library.figures({ campaign: campName, archetype: arch || undefined, limit: 30 }),
        api.library.sim(),
      ])
      setSt(s)
      if (s?.campaigns?.length && !s.campaigns.includes(campName)) {
        setCampName(s.campaigns[0])
      }
      setCamp(c)
      setCards(cd)
      setFigs(fg)
      setSim(sm)
      setError("")
    } catch (e) {
      setError(msg(e))
    }
  }, [campName, arch])

  useEffect(() => {
    void load()
  }, [load])

  async function runRerank(e: FormEvent) {
    e.preventDefault()
    if (!query.trim()) {
      setRerank(null)
      void load()
      return
    }
    setBusy(true)
    setError("")
    try {
      const r = await api.library.rerank({ query: query.trim(), campaign: campName, limit: 25 })
      setRerank(r)
    } catch (err) {
      setError(msg(err))
    } finally {
      setBusy(false)
    }
  }

  const campaignChoices = (st?.campaigns?.length ? st.campaigns : ["default"]).map((c) => ({ value: c, label: c }))
  const shownCards = rerank ? rerank.items : cards

  return (
    <>
      {error ? <Banner title={error} /> : null}

      <section className="cm-card" aria-label="Library-1M and Cammuteur-R1 status">
        <div className="cm-rowline">
          <span className="k">Library-1M</span>
          <span className="v">
            {st ? `${st.total_cards} reading cards, ${st.total_figures} distilled figures, ${st.active_sim_rules} active CRSI SIM rules` : "Loading"}
          </span>
          <Status kind={camp?.ready ? "ok" : "warn"}>{camp?.ready ? "Campaign gate ready" : "Campaign in progress"}</Status>
        </div>
        <div className="cm-rowline">
          <span className="k">Cammuteur-R1</span>
          <span className="v mono cm-small">{st?.reranker_online ? st.reranker_model : "Lexical + Tree fallback"}</span>
          <Status kind={st?.reranker_online ? "ok" : "idle"}>{st?.reranker_online ? "ONNX online" : "Fallback"}</Status>
        </div>
        <div className="cm-rowline">
          <span className="k">Embeddings</span>
          <span className="v mono cm-small">{st?.tei_online ? st.tei_model : "FTS5 BM25"}</span>
          <Status kind={st?.tei_online ? "ok" : "idle"}>{st?.tei_online ? "TEI online" : "BM25"}</Status>
        </div>
        {camp ? (
          <div className="cm-rowline">
            <span className="k">Archetypes</span>
            <span className="v cm-chips">
              {Object.entries(camp.archetype_counts).map(([k, v]) => (
                <Tag key={k} warn={v < camp.min_per_archetype}>
                  {`${k}: ${v}/${camp.min_per_archetype}`}
                </Tag>
              ))}
            </span>
            <span className="mono cm-small">{`Mean q = ${camp.mean_posterior_q.toFixed(3)}`}</span>
          </div>
        ) : null}
      </section>

      <form onSubmit={runRerank} className="cm-bar">
        <Pick label="Campaign" value={campName} onChange={setCampName} options={campaignChoices} />
        <Pick label="Archetype" value={arch} onChange={setArch} options={archetypeOptions} />
        <div className="cm-field grow">
          <TextInput
            label="Cammuteur-R1 + Tree-Decision query"
            value={query}
            onChange={setQuery}
            placeholder="Rerank sources with zero authority bias and 2-fold Platt posteriors..."
          />
        </div>
        <Button type="submit" variant="primary" busy={busy}>
          {busy ? "Reranking" : "Rerank"}
        </Button>
      </form>

      <div className="cm-card">
        <div className="cm-cardh">
          <h2>
            {rerank ? `Reranked sources (${rerank.reranker_engine})` : "Verified reading cards"}
            <Tag>{`${shownCards.length} shown`}</Tag>
          </h2>
          {rerank ? (
            <Button size="sm" onClick={() => setRerank(null)}>
              Clear rerank
            </Button>
          ) : null}
        </div>
        <div className="cm-scroll">
          <table className="cm-tbl" aria-label="Library reading cards">
            <thead>
              <tr>
                <th scope="col">Source</th>
                <th scope="col">Title &amp; concept</th>
                <th scope="col" className="num">
                  Posterior q
                </th>
                <th scope="col">Verdict</th>
              </tr>
            </thead>
            <tbody>
              {shownCards.map((c) => (
                <tr key={c.id}>
                  <th scope="row" className="mono cm-small" data-l="Source">
                    {c.id}
                  </th>
                  <td className="wide" data-l="Title & concept">
                    <span className="name">{c.title}</span>
                    <span className="sub mono">{`${c.concept} (${c.year || "—"})`}</span>
                  </td>
                  <td className="num mono cm-small" data-l="Posterior q">
                    {"combined_score" in c && typeof c.combined_score === "number"
                      ? `${c.combined_score.toFixed(3)} (q=${c.posterior_q.toFixed(3)})`
                      : c.posterior_q.toFixed(3)}
                  </td>
                  <td data-l="Verdict">
                    <Tag warn={c.verdict === "reject" || c.verdict === "use-with-conditions"}>{c.verdict}</Tag>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {shownCards.length === 0 ? <p className="cm-empty">No reading cards stored for this campaign yet.</p> : null}
      </div>

      <div className="cm-card">
        <div className="cm-cardh">
          <h2>
            Distilled SOTA figures <Tag>{`${figs.length} shown`}</Tag>
          </h2>
        </div>
        <div className="cm-scroll">
          <table className="cm-tbl" aria-label="Distilled SOTA figures">
            <thead>
              <tr>
                <th scope="col">Archetype</th>
                <th scope="col">Paper &amp; figure</th>
                <th scope="col">Visual accommodation</th>
              </tr>
            </thead>
            <tbody>
              {figs.map((f) => (
                <tr key={f.id}>
                  <td data-l="Archetype">
                    <Tag>{f.archetype}</Tag>
                  </td>
                  <th scope="row" className="mono cm-small" data-l="Paper & figure">
                    {`${f.paper_id} ${f.figure_num}`}
                  </th>
                  <td className="wide" data-l="Visual accommodation">
                    <span className="cm-text">{f.what_works || f.visual_traits}</span>
                    {f.panel_layout ? <span className="sub">{f.panel_layout}</span> : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {figs.length === 0 ? <p className="cm-empty">No distilled figure records matched this filter.</p> : null}
      </div>

      <div className="cm-card">
        <div className="cm-cardh">
          <h2>
            Active CRSI Self-Improvement Memory (cammut.sim/1) <Tag>{`${sim.length} active`}</Tag>
          </h2>
        </div>
        <div className="cm-scroll">
          <table className="cm-tbl" aria-label="CRSI Self-Improvement Memory">
            <thead>
              <tr>
                <th scope="col">Rule key</th>
                <th scope="col">Directive</th>
                <th scope="col" className="num">
                  Score
                </th>
              </tr>
            </thead>
            <tbody>
              {sim.map((r) => (
                <tr key={r.id}>
                  <th scope="row" className="mono cm-small" data-l="Rule key">
                    {r.rule_key}
                    <span className="sub">{r.domain}</span>
                  </th>
                  <td className="wide" data-l="Directive">
                    <span className="cm-text">{r.directive}</span>
                    <span className="sub">{`Root cause: ${r.root_cause}`}</span>
                  </td>
                  <td className="num mono cm-small" data-l="Score">
                    {r.score.toFixed(2)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {sim.length === 0 ? <p className="cm-empty">No active CRSI SIM rules recorded yet.</p> : null}
      </div>
    </>
  )
}
