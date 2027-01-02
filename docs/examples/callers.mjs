// Render a small, one-hop get_callers response. See docs/cli-and-config.md.
import { readFile } from 'node:fs/promises'
import { createNativeEngine } from '@nexusfox88/iso-topology-sdk/node'

const [, , file, projection = 'top'] = process.argv
if (!file || !['top', 'iso'].includes(projection)) {
  throw new Error('Usage: node callers.mjs callers.json [top|iso]')
}
const result = JSON.parse(await readFile(file, 'utf8'))
if (result.tool !== 'get_callers' || !result.data?.found) {
  throw new Error('Expected a resolved get_callers result')
}
const { target, callers } = result.data
if (!callers?.length || callers.length > 3 || callers.length !== result.returned) {
  throw new Error('Select one to three callers with the query limit')
}

// Keep the UID as identity even when two packages define the same name.
const symbols = [...callers.map(c => c.symbol), target]
const ids = symbols.map(s => s.uid)
if (new Set(ids).size !== ids.length || ids.some(id => !/^[a-f0-9]{32}$/.test(id))) {
  throw new Error('This example requires distinct UIDs (no self or parallel calls)')
}
callers.sort((a, b) => a.symbol.uid.localeCompare(b.symbol.uid))

const mid = (callers.length - 1) / 2
const paper = '#f6f8fb'
const ink = '#152d48'
const chars = Math.max(19, ...symbols.flatMap(s => [s.qualified_name.length, s.file.length + 6]))
const width = 50 + 13 * chars

function card(id, label, wx, wy, top, side, color) {
  return {
    id, label, shape: 'rectangle', offset: { wx, wy, wz: 0 },
    geom: { w: width, d: 124, h: 24 },
    style: {
      palette: { top, left: side, right: side },
      stroke: { color: top, width: 1 },
      text: { family: 'Source Sans Pro', size: 23, weight: '600', color },
    },
  }
}

const subtitle = result.truncated ? `Showing ${callers.length} of ${result.total}` : target.file
const dest = 's_' + target.uid
const parts = [card(dest, target.qualified_name + '\n' + subtitle, width + 220, mid * 230, ink, '#091a2e', '#ffffff')]
const connectors = callers.map(({ symbol, edge_kind, sites }, i) => {
  if (!['CALLS', 'LIKELY_CALLS'].includes(edge_kind)) throw new Error('Unknown edge kind')
  const likely = edge_kind === 'LIKELY_CALLS'
  const color = likely ? '#974114' : '#075f55'
  const port = i < mid ? 'back' : i > mid ? 'front' : 'left'
  const stroke = { color, width: 4 }
  if (likely) stroke.dash = '10 8'
  const id = 's_' + symbol.uid
  const location = symbol.file + (sites?.length ? ':' + sites[0].line : '')
  parts.push(card(id, symbol.qualified_name + '\n' + location, 0, i * 230,
    likely ? '#ffe3c6' : '#ccefe7', likely ? '#db9d68' : '#69b6a6', color))
  return {
    from: id + '.port-right', to: dest + '.port-' + port,
    label: likely ? 'Inferred' : 'Direct', labelFontSize: 22, labelBg: paper, labelColor: color,
    stroke, arrow: 'triangle', routing: 'orthogonal2',
  }
})

const source = {
  canvas: { iconMode: 'face', padding: 36, background: paper, aspectRatio: -1 },
  nodes: { scene: { shape: 'composite', parts, connectors } },
}
const engine = await createNativeEngine()
try {
  const doc = engine.open(JSON.stringify(source), { format: 'json' })
  const { svg } = await engine.render(doc, { projection })
  process.stdout.write(svg)
} finally {
  engine.dispose()
}
