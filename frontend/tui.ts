// ascii TUI — single pane terminal log viewer
// run: bun run tui.ts

// --- Types ---

interface LogEntry {
  id: number
  level: 'DEBUG' | 'INFO' | 'WARN' | 'ERROR' | 'ASCII'
  component: string
  message: string
  timestamp: number
  fields?: Record<string, unknown>
  file?: string
  line?: number
  func?: string
}

interface Row {
  entry: LogEntry
  timestamp: string      // cached
  compLabel: string      // cached truncated component
  expanded: boolean
  detailText: string | null // cached pretty-print
  // ASCII type: pre-split lines + widest line width
  asciiLines: string[] | null
  asciiMaxWidth: number
}

// --- ANSI helpers ---

const ESC = '\x1b['
const CLEAR = ESC + '2J'
const HOME = ESC + 'H'
const HIDE_CURSOR = ESC + '?25l'
const SHOW_CURSOR = ESC + '?25h'
const ALT_SCREEN_ON = ESC + '?1049h'
const ALT_SCREEN_OFF = ESC + '?1049l'
const RESET = ESC + '0m'

function rgb(r: number, g: number, b: number): string { return `${ESC}38;2;${r};${g};${b}m` }
function bgRgb(r: number, g: number, b: number): string { return `${ESC}48;2;${r};${g};${b}m` }
function moveTo(row: number, col: number): string { return `${ESC}${row};${col}H` }

// parse hex to rgb
function hex(h: string): [number, number, number] {
  h = h.replace('#', '')
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
}

function fgHex(h: string) { const [r, g, b] = hex(h); return rgb(r, g, b) }
function bgHex(h: string) { const [r, g, b] = hex(h); return bgRgb(r, g, b) }

// --- Theme (matching dark theme from theme.ts) ---

const theme = {
  bg:         '#0d1117',
  fg:         '#e6edf3',
  fgDim:      '#7d8590',
  selection:  '#1c2a3a',
  levelDebug: { fg: '#60a5fa', bg: '#152238' },
  levelInfo:  { fg: '#3fb950', bg: '#12261a' },
  levelWarn:  { fg: '#d29922', bg: '#2a1f0a' },
  levelError: { fg: '#f85149', bg: '#2d1214' },
}

function levelColors(level: LogEntry['level']) {
  switch (level) {
    case 'DEBUG': return theme.levelDebug
    case 'INFO':  return theme.levelInfo
    case 'WARN':  return theme.levelWarn
    case 'ERROR': return theme.levelError
    case 'ASCII': return { fg: '#3fb950', bg: '#111922' }
  }
}

// --- Component colors (golden angle rotation, ANSI true color) ---

const compColorCache = new Map<string, { fg: string, bg: string }>()
let compIdx = 0
const GOLDEN_ANGLE = 137.508

function hslToRgb(h: number, s: number, l: number): [number, number, number] {
  s /= 100; l /= 100
  const c = (1 - Math.abs(2 * l - 1)) * s
  const x = c * (1 - Math.abs((h / 60) % 2 - 1))
  const m = l - c / 2
  let r = 0, g = 0, b = 0
  if (h < 60)       { r = c; g = x }
  else if (h < 120) { r = x; g = c }
  else if (h < 180) { g = c; b = x }
  else if (h < 240) { g = x; b = c }
  else if (h < 300) { r = x; b = c }
  else               { r = c; b = x }
  return [Math.round((r + m) * 255), Math.round((g + m) * 255), Math.round((b + m) * 255)]
}

function getCompColor(component: string): { fg: string, bg: string } {
  let c = compColorCache.get(component)
  if (c) return c
  const hue = (compIdx * GOLDEN_ANGLE) % 360
  compIdx++
  const [fr, fg, fb] = hslToRgb(hue, 70, 75)
  const [br, bg_, bb] = hslToRgb(hue, 40, 15)
  c = { fg: rgb(fr, fg, fb), bg: bgRgb(br, bg_, bb) }
  compColorCache.set(component, c)
  return c
}

// --- State ---

let rows: Row[] = []
let scrollOffset = 0      // index of first visible row
let selectedIdx = 0        // currently highlighted row (relative to rows array)
let autoScroll = true      // stick to bottom
let termW = process.stdout.columns || 80
let termH = process.stdout.rows || 24
let dirty = true

// column widths
const COL_TIME = 9
const COL_LEVEL = 6
const COL_COMP = 16

// --- Row preparation ---

function makeRow(entry: LogEntry): Row {
  const timestamp = new Date(entry.timestamp).toLocaleTimeString('en-US', { hour12: false })
  const compLabel = entry.component.length > COL_COMP - 1
    ? entry.component.slice(0, COL_COMP - 2) + '~'
    : entry.component.padEnd(COL_COMP - 1)

  // ASCII type: pre-split and measure
  if (entry.level === 'ASCII') {
    const asciiLines = entry.message.split('\n')
    const asciiMaxWidth = asciiLines.reduce((max, l) => Math.max(max, stripAnsi(l).length), 0)
    return { entry, timestamp, compLabel, expanded: false, detailText: null, asciiLines, asciiMaxWidth }
  }

  let detailText: string | null = null
  if (entry.fields && Object.keys(entry.fields).length > 0) {
    const parts: string[] = []
    if (entry.file) parts.push(`  source: ${entry.file}:${entry.line} ${entry.func || ''}`)
    const jsonLines = JSON.stringify(entry.fields, null, 2).split('\n')
    for (const jl of jsonLines) parts.push('  ' + jl)
    detailText = parts.join('\n')
  }

  return { entry, timestamp, compLabel, expanded: false, detailText, asciiLines: null, asciiMaxWidth: 0 }
}

// strip ANSI escape sequences for width measurement
function stripAnsi(s: string): string {
  return s.replace(/\x1b\[[0-9;]*m/g, '')
}

// --- How many display lines does a row take? ---

function rowDisplayLines(row: Row): number {
  // ASCII blocks: top border + lines + bottom border
  if (row.asciiLines) return row.asciiLines.length + 2
  if (!row.expanded || !row.detailText) return 1
  return 1 + row.detailText.split('\n').length
}

// --- Search / Filter ---

let searchMode = false
let searchQuery = ''
let filteredIndices: number[] | null = null // null = show all

function rebuildFilter() {
  if (!searchQuery) {
    filteredIndices = null
    return
  }
  const q = searchQuery.toLowerCase()
  filteredIndices = []
  for (let i = 0; i < rows.length; i++) {
    const r = rows[i]
    if (r.entry.message.toLowerCase().includes(q) ||
        r.entry.component.toLowerCase().includes(q) ||
        (r.detailText?.toLowerCase().includes(q))) {
      filteredIndices.push(i)
    }
  }
}

function getVisibleRows(): number[] {
  return filteredIndices ?? rows.map((_, i) => i)
}

// --- Rendering ---

function render() {
  if (!dirty) return
  dirty = false

  const buf: string[] = []
  buf.push(HOME)
  buf.push(bgHex(theme.bg))

  // search bar takes a line if active
  const searchBarH = searchMode ? 1 : 0
  const logAreaH = termH - 1 - searchBarH // -1 for status bar

  // search bar
  if (searchMode) {
    buf.push(moveTo(1, 1))
    buf.push(bgHex('#161b22') + fgHex(theme.fg))
    const prompt = '/' + searchQuery + '_'
    const matchCount = filteredIndices ? ` (${filteredIndices.length} matches)` : ''
    buf.push((prompt + matchCount).slice(0, termW).padEnd(termW))
    buf.push(RESET)
  }

  // get row indices to iterate (filtered or all)
  const allVisible = getVisibleRows()

  // calculate visible rows accounting for expanded detail lines
  let linesUsed = 0
  let visibleRows: number[] = []

  // find scrollOffset within allVisible
  let startFrom = 0
  for (let i = 0; i < allVisible.length; i++) {
    if (allVisible[i] >= scrollOffset) { startFrom = i; break }
  }

  for (let i = startFrom; i < allVisible.length && linesUsed < logAreaH; i++) {
    const ri = allVisible[i]
    const lines = rowDisplayLines(rows[ri])
    if (linesUsed + lines > logAreaH) break
    visibleRows.push(ri)
    linesUsed += lines
  }

  let screenRow = 1 + searchBarH
  for (const ri of visibleRows) {
    const row = rows[ri]
    const e = row.entry
    const isSelected = ri === selectedIdx

    // --- ASCII block rendering ---
    if (row.asciiLines) {
      const rawLines = row.asciiLines
      const selBg = isSelected ? bgHex(theme.selection) : bgHex('#111922')
      const borderColor = fgHex('#3fb950')
      const textColor = fgHex(theme.fg)

      // strip common leading whitespace
      const nonEmpty = rawLines.filter(l => l.trim().length > 0)
      const minIndent = nonEmpty.length > 0
        ? nonEmpty.reduce((min, l) => Math.min(min, l.length - l.trimStart().length), Infinity)
        : 0
      const lines = rawLines.map(l => l.slice(minIndent))

      // measure content width after stripping indent
      const contentW = lines.reduce((max, l) => Math.max(max, stripAnsi(l).length), 0)

      // box scales: fits content with padding, but clamps to terminal width
      const innerW = Math.min(contentW + 2, termW - 4) // 1 pad each side inside box
      const boxW = innerW + 2 // +2 for │ borders
      const leftPad = Math.max(0, Math.floor((termW - boxW) / 2))

      // top border
      buf.push(moveTo(screenRow, 1))
      buf.push(bgHex(theme.bg) + ' '.repeat(termW))
      buf.push(moveTo(screenRow, leftPad + 1))
      buf.push(selBg + borderColor)
      buf.push('╭' + '─'.repeat(boxW - 2) + '╮')
      buf.push(RESET)
      screenRow++

      // content lines
      for (const line of lines) {
        buf.push(moveTo(screenRow, 1))
        buf.push(bgHex(theme.bg) + ' '.repeat(termW))
        buf.push(moveTo(screenRow, leftPad + 1))
        buf.push(selBg + borderColor + '│')
        buf.push(selBg + textColor)
        const stripped = stripAnsi(line)
        const visLen = stripped.length
        if (visLen + 2 > innerW) {
          // truncate if wider than box
          buf.push(' ' + line.slice(0, innerW - 2) + '~')
        } else {
          buf.push(' ' + line + ' '.repeat(innerW - visLen - 1))
        }
        buf.push(selBg + borderColor + '│' + RESET)
        screenRow++
      }

      // bottom border
      buf.push(moveTo(screenRow, 1))
      buf.push(bgHex(theme.bg) + ' '.repeat(termW))
      buf.push(moveTo(screenRow, leftPad + 1))
      buf.push(selBg + borderColor)
      buf.push('╰' + '─'.repeat(boxW - 2) + '╯')
      buf.push(RESET)
      screenRow++
      continue
    }

    // --- Normal row rendering ---
    const lc = levelColors(e.level)
    const cc = getCompColor(e.component)

    // row background: error=red tint, warn=yellow tint, selected, or default
    let rowBg: string
    if (isSelected) {
      rowBg = bgHex(theme.selection)
    } else if (e.level === 'ERROR') {
      rowBg = bgHex('#2d1214')
    } else if (e.level === 'WARN') {
      rowBg = bgHex('#2a1f0a')
    } else {
      rowBg = bgHex(theme.bg)
    }

    buf.push(moveTo(screenRow, 1))
    buf.push(rowBg)

    // timestamp
    buf.push(fgHex(theme.fgDim))
    buf.push(row.timestamp.padEnd(COL_TIME))

    // level with bg
    buf.push(bgHex(lc.bg) + fgHex(lc.fg))
    buf.push(e.level.padEnd(COL_LEVEL))

    // component with auto-color bg
    buf.push(cc.bg + cc.fg)
    buf.push(row.compLabel.padEnd(COL_COMP))

    // message + expand indicator
    buf.push(rowBg + fgHex(theme.fg))
    const hasDetail = row.detailText !== null
    const indicatorW = hasDetail ? 2 : 0
    const msgSpace = termW - COL_TIME - COL_LEVEL - COL_COMP - indicatorW
    const msg = e.message.length > msgSpace ? e.message.slice(0, msgSpace - 1) + '~' : e.message.padEnd(msgSpace)
    buf.push(msg)

    if (hasDetail) {
      buf.push(fgHex(theme.fgDim))
      buf.push(row.expanded ? ' -' : ' +')
    }

    buf.push(RESET)
    screenRow++

    // detail lines if expanded
    if (row.expanded && row.detailText) {
      const detailLines = row.detailText.split('\n')
      for (const dl of detailLines) {
        if (screenRow > logAreaH + searchBarH) break
        buf.push(moveTo(screenRow, 1))
        buf.push(bgHex(theme.bg) + fgHex(theme.fgDim))
        const padded = dl.length > termW ? dl.slice(0, termW) : dl.padEnd(termW)
        buf.push(padded)
        buf.push(RESET)
        screenRow++
      }
    }
  }

  // clear remaining lines
  while (screenRow <= logAreaH + searchBarH) {
    buf.push(moveTo(screenRow, 1))
    buf.push(bgHex(theme.bg))
    buf.push(' '.repeat(termW))
    screenRow++
  }

  // status bar
  buf.push(moveTo(termH, 1))
  buf.push(bgHex('#161b22') + fgHex(theme.fg))
  const status = ` ${rows.length} entries | row ${selectedIdx + 1}/${rows.length} | ${autoScroll ? 'AUTO' : 'SCROLL'} `
  const keys = ' [j/k] navigate  [enter] expand  [G] bottom  [g] top  [q] quit '
  const statusLine = (status + keys).slice(0, termW).padEnd(termW)
  buf.push(statusLine)
  buf.push(RESET)

  process.stdout.write(buf.join(''))
}

// --- Scroll management ---

function ensureSelectedVisible() {
  const vis = getVisibleRows()
  const logAreaH = termH - 1 - (searchMode ? 1 : 0)

  // find selected position in visible list
  const selPos = vis.indexOf(selectedIdx)
  if (selPos < 0 && vis.length > 0) {
    // selected row not in filtered set — snap to nearest
    selectedIdx = vis[vis.length - 1]
    scrollToBottom()
    return
  }

  // count lines from scrollOffset to selectedIdx within visible rows
  const scrollPos = vis.indexOf(scrollOffset)
  let lines = 0
  for (let i = Math.max(0, scrollPos); i < selPos; i++) {
    lines += rowDisplayLines(rows[vis[i]])
  }

  // if selected is below viewport
  if (lines >= logAreaH || scrollPos > selPos) {
    scrollOffset = selectedIdx
    // try to center
    let linesAbove = 0
    for (let i = selPos - 1; i >= 0; i--) {
      linesAbove += rowDisplayLines(rows[vis[i]])
      if (linesAbove >= Math.floor(logAreaH / 2)) { scrollOffset = vis[i]; break }
    }
  }
  // if selected is above viewport
  if (selectedIdx < scrollOffset) {
    scrollOffset = selectedIdx
  }
}

function scrollToBottom() {
  const vis = getVisibleRows()
  if (vis.length === 0) return
  selectedIdx = vis[vis.length - 1]
  autoScroll = true
  const logAreaH = termH - 1 - (searchMode ? 1 : 0)
  // work backwards through visible rows to fill screen
  let lines = 0
  scrollOffset = selectedIdx
  for (let i = vis.length - 1; i >= 0; i--) {
    lines += rowDisplayLines(rows[vis[i]])
    if (lines > logAreaH) { scrollOffset = vis[i + 1] ?? vis[i]; break }
    scrollOffset = vis[i]
  }
}

// --- Input handling ---

function setupInput() {
  process.stdin.setRawMode(true)
  process.stdin.resume()
  process.stdin.setEncoding('utf8')

  process.stdin.on('data', (key: string) => {
    // ctrl-c always quits
    if (key === '\x03') { shutdown(); return }

    // search mode input
    if (searchMode) {
      if (key === '\x1b' || key === '\r') {
        // escape or enter: exit search mode, keep filter
        searchMode = false
        dirty = true; render(); return
      }
      if (key === '\x7f' || key === '\b') {
        // backspace
        searchQuery = searchQuery.slice(0, -1)
        rebuildFilter(); dirty = true; render(); return
      }
      // printable characters
      if (key.length === 1 && key >= ' ') {
        searchQuery += key
        rebuildFilter(); dirty = true; render(); return
      }
      return
    }

    // q to quit (not in search mode)
    if (key === 'q') { shutdown(); return }

    // / to enter search
    if (key === '/') {
      searchMode = true
      searchQuery = ''
      filteredIndices = null
      autoScroll = false
      dirty = true; render(); return
    }

    // navigation helpers for filtered mode
    const vis = getVisibleRows()
    const curPos = vis.indexOf(selectedIdx)

    // arrow up / k
    if (key === '\x1b[A' || key === 'k') {
      if (curPos > 0) {
        selectedIdx = vis[curPos - 1]
        autoScroll = false
        ensureSelectedVisible()
        dirty = true
      }
    }

    // arrow down / j
    if (key === '\x1b[B' || key === 'j') {
      if (curPos < vis.length - 1) {
        selectedIdx = vis[curPos + 1]
        if (curPos + 1 === vis.length - 1) autoScroll = true
        ensureSelectedVisible()
        dirty = true
      }
    }

    // page up
    if (key === '\x1b[5~') {
      autoScroll = false
      const target = Math.max(0, curPos - (termH - 2))
      selectedIdx = vis[target] ?? vis[0]
      ensureSelectedVisible()
      dirty = true
    }

    // page down
    if (key === '\x1b[6~') {
      const target = Math.min(vis.length - 1, curPos + (termH - 2))
      selectedIdx = vis[target] ?? vis[vis.length - 1]
      if (target >= vis.length - 1) autoScroll = true
      ensureSelectedVisible()
      dirty = true
    }

    // home / g — jump to top
    if (key === '\x1b[H' || key === '\x1b[1~' || key === 'g') {
      autoScroll = false
      selectedIdx = vis[0] ?? 0
      scrollOffset = selectedIdx
      dirty = true
    }

    // end / G — jump to bottom
    if (key === '\x1b[F' || key === '\x1b[4~' || key === 'G') {
      scrollToBottom()
      dirty = true
    }

    // Escape clears search filter when not in search mode
    if (key === '\x1b' && !searchMode && filteredIndices) {
      searchQuery = ''
      filteredIndices = null
      dirty = true
    }

    // enter — toggle expand
    if (key === '\r') {
      const row = rows[selectedIdx]
      if (row && row.detailText) {
        row.expanded = !row.expanded
        ensureSelectedVisible()
        dirty = true
      }
    }

    if (dirty) render()
  })
}

// --- Terminal management ---

function onResize() {
  termW = process.stdout.columns || 80
  termH = process.stdout.rows || 24
  dirty = true
  if (autoScroll) scrollToBottom()
  render()
}

function shutdown() {
  process.stdout.write(SHOW_CURSOR + ALT_SCREEN_OFF + RESET)
  process.stdin.setRawMode(false)
  process.exit(0)
}

// --- Public API ---

const MAX_ROWS = 1500

export function addEntry(entry: LogEntry) {
  const row = makeRow(entry)
  rows.push(row)
  // enforce cap
  if (rows.length > MAX_ROWS) {
    const trim = rows.length - MAX_ROWS
    rows.splice(0, trim)
    selectedIdx = Math.max(0, selectedIdx - trim)
    scrollOffset = Math.max(0, scrollOffset - trim)
  }
  if (autoScroll) {
    scrollToBottom()
  }
  dirty = true
}

// --- Init ---

process.stdout.write(ALT_SCREEN_ON + HIDE_CURSOR + CLEAR)
process.on('SIGWINCH', onResize)
process.on('SIGINT', shutdown)
process.on('SIGTERM', shutdown)
setupInput()

// --- Mode: stream from fd3 (piped by ascii attach) or mock ---

const isMock = process.argv.includes('--mock')

if (isMock) {
  startMockMode()
} else {
  startStreamMode()
}

render()

// --- Stream mode: read JSON lines from fd 3 (piped by Go CLI) ---

function startStreamMode() {
  const fd = parseInt(process.env.ASCII_LOG_FD || '3', 10)
  let file: any
  try {
    file = Bun.file(`/dev/fd/${fd}`)
  } catch {
    // fallback: read from fd 0 (stdin) if no fd3
    // but stdin is in raw mode for keys, so we need fd3
    process.stderr.write('error: no log stream (ASCII_LOG_FD not set). Use --mock for demo.\n')
    shutdown()
    return
  }

  // read lines from the fd using a readable stream
  const stream = file.stream()
  const reader = stream.getReader()
  let buffer = ''

  async function pump() {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      buffer += new TextDecoder().decode(value)
      const lines = buffer.split('\n')
      buffer = lines.pop() || ''
      for (const line of lines) {
        if (!line.trim()) continue
        try {
          const ev = JSON.parse(line)

          // hide backend-only events by default
          if (ev.entry_type === 'dump' || ev.entry_type === 'profile') {
            continue
          }

          const level = mapEventLevel(ev)
          const component = (ev.component || ev.stream || 'unknown') as string
          const entry: LogEntry = {
            id: Date.now() + Math.random(),
            level,
            component,
            message: ev.text || '',
            timestamp: Date.now(),
            fields: ev.fields,
            file: ev.source_file,
            line: ev.source_line,
            func: ev.source_func,
          }
          addEntry(entry)
        } catch {
          // skip malformed lines
        }
      }
      render()
    }
  }

  pump().catch(() => {})
}

function mapEventLevel(ev: any): LogEntry['level'] {
  if (ev.entry_type === 'ascii') return 'ASCII'

  if (ev.level) {
    const upper = String(ev.level).toUpperCase()
    if (upper === 'DEBUG' || upper === 'INFO' || upper === 'WARN' || upper === 'ERROR') {
      return upper as LogEntry['level']
    }
  }

  return streamToLevel(ev.stream)
}

function streamToLevel(stream: string | undefined): LogEntry['level'] {
  switch (stream) {
    case 'stderr': return 'ERROR'
    case 'build': return 'WARN'
    case 'system': return 'INFO'
    default: return 'INFO'
  }
}

// --- Mock mode ---

function startMockMode() {
  const MOCK_COMPS = ['merge_worker', 'ingest_pipe', 'compaction', 'api_gateway', 'scheduler']
  const MOCK_MSGS: Record<LogEntry['level'], string[]> = {
    DEBUG: ['segment scan started', 'checking shard health', 'buffer flush triggered', 'gc cycle complete'],
    INFO: ['worker started and processing requests', 'compaction finished', 'new connection accepted', 'checkpoint saved to disk'],
    WARN: ['slow query: SELECT * FROM events took 3200ms', 'retry attempt 3/5', 'disk usage above 80%', 'pool near limit'],
    ERROR: ['write failed: disk full on /data/vol0', 'connection refused 10.0.0.5:5432', 'index corruption in seg_042', 'timeout waiting for lock'],
  }

  let mockId = 0
  function mockEntry(): LogEntry {
    const lvls: LogEntry['level'][] = ['DEBUG', 'INFO', 'INFO', 'INFO', 'WARN', 'ERROR']
    const level = lvls[Math.floor(Math.random() * lvls.length)]
    const comp = MOCK_COMPS[Math.floor(Math.random() * MOCK_COMPS.length)]
    const msgs = MOCK_MSGS[level]
    return {
      id: mockId++, level, component: comp,
      message: msgs[Math.floor(Math.random() * msgs.length)],
      timestamp: Date.now(),
      fields: Math.random() > 0.3 ? {
        shard: Math.floor(Math.random() * 8),
        duration_ms: Math.floor(Math.random() * 5000),
        path: `/data/seg_${String(Math.floor(Math.random() * 100)).padStart(3, '0')}`,
      } : undefined,
      file: `internal/${comp}/${comp}.go`,
      line: Math.floor(Math.random() * 500), func: 'Process',
    }
  }

  const MOCK_ASCII_BLOCKS = [
    `  ╔═══════════════════════╗
  ║   BUILD SUCCESSFUL    ║
  ╠═══════════════════════╣
  ║  Tests:    42 passed  ║
  ║  Coverage: 87.3%      ║
  ║  Duration: 3.2s       ║
  ╚═══════════════════════╝`,
    `  ● COMPACTION REPORT
  ├─ segments merged: 48
  ├─ bytes reclaimed: 2.1GB
  ├─ duration: 14.2s
  └─ next run: 30m`,
  ]

  for (let i = 0; i < 200; i++) {
    const e = mockEntry()
    e.timestamp = Date.now() - (200 - i) * 100
    addEntry(e)
  }

  let asciiCounter = 0
  setInterval(() => { addEntry(mockEntry()); render() }, 100)
  setInterval(() => {
    addEntry({
      id: mockId++, level: 'ASCII', component: 'system',
      message: MOCK_ASCII_BLOCKS[asciiCounter++ % MOCK_ASCII_BLOCKS.length],
      timestamp: Date.now(),
    })
    render()
  }, 5000)
}
