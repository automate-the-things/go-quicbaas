// The toolchain image build runs this check on the installed module:
//   node npm-tar-stream_test.js <npm directory>
'use strict'
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const zlib = require('node:zlib')
const { Readable } = require('node:stream')

const tar = require(path.join(process.argv[2], 'node_modules', 'npm-tar-stream'))
const work = fs.mkdtempSync(path.join(os.tmpdir(), 'npm-tar-stream-'))
const timer = setTimeout(() => {
  console.error('npm-tar-stream: an archive did not finish in 30 s')
  process.exit(1)
}, 30000)

// unpack feeds the archive as npm does, in parts that arrive over time.
let runs = 0
const unpack = data => new Promise((resolve, reject) => {
  const cwd = path.join(work, `out${++runs}`)
  fs.mkdirSync(cwd)
  const parts = async function * () {
    for (let i = 0; i < data.length; i += 65536) {
      await new Promise(done => setImmediate(done))
      yield data.subarray(i, i + 65536)
    }
  }
  const out = tar.x({ cwd, strip: 1, filter: (name, entry) => !/Link$/.test(entry.type) })
  out.on('end', () => resolve(cwd))
  out.on('error', reject)
  Readable.from(parts()).pipe(out)
})

const main = async () => {
  const src = path.join(work, 'package')
  const big = Buffer.alloc(3 << 20, 'quicbaas')
  fs.mkdirSync(src)
  fs.writeFileSync(path.join(src, 'big'), big)
  fs.writeFileSync(path.join(src, 'small'), 'small')
  fs.symlinkSync('/etc/passwd', path.join(src, 'link'))

  const plain = await tar.c({ cwd: work, portable: true }, ['package']).concat()
  const padding = Buffer.alloc(1 << 20)
  for (const [name, data] of [
    ['gzip', zlib.gzipSync(plain)],
    ['padded', Buffer.concat([plain, padding])],
    ['bytes after gzip', Buffer.concat([zlib.gzipSync(plain, { level: 0 }), padding])],
  ]) {
    const cwd = await unpack(data)
    assert.deepEqual(fs.readdirSync(cwd).sort(), ['big', 'small'], name)
    assert.ok(fs.readFileSync(path.join(cwd, 'big')).equals(big), name)
  }
  await assert.rejects(unpack(zlib.gzipSync(plain, { level: 0 }).subarray(0, 1 << 20)), 'a cut archive')
  await assert.rejects(unpack(Buffer.alloc(1 << 20, 'x')), 'not an archive')

  const sizes = {}
  tar.t({ onentry: entry => { sizes[entry.path] = entry.size } }).end(plain)
  assert.equal(sizes['package/big'], big.length, 'list ends before end() returns')
}

main().then(() => clearTimeout(timer), er => {
  console.error(er)
  process.exitCode = 1
}).finally(() => fs.rmSync(work, { recursive: true, force: true }))
