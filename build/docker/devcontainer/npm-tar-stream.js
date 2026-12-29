// npm's bundled packages call node-tar through the stream interface of tar 7.
// tar 8 has promises and web streams in its place. This module gives those
// callers the tar 7 form of the commands they use, on top of tar 8.
'use strict'
const { EventEmitter } = require('node:events')
const { PassThrough, Readable, Writable } = require('node:stream')
const { Minipass } = require('minipass')
const tar = require('tar')

// create gives a Minipass stream of the archive, to pipe or to collect.
const create = (opt, files) => {
  if (opt.file) {
    return tar.create(opt, files)
  }
  const out = new Minipass()
  Readable.fromWeb(tar.create(opt, files))
    .on('error', er => out.emit('error', er))
    .pipe(out)
  return out
}

// extract gives a writable stream. It emits 'end' and finishes only when the
// last entry is on disk, and it fails when the extraction fails.
const extract = (opt, files) => {
  if (opt.file) {
    return tar.extract(opt, files)
  }
  const input = new PassThrough()
  const done = tar.extract({ ...opt, input }, files)
  // tar closes the input at the end of the archive. A write that waits for
  // 'drain' then gets no event, so the end of the extraction releases it.
  let release
  let ended = false
  const settle = er => {
    ended = true
    const cb = release
    release = undefined
    er ? out.destroy(er) : cb?.()
  }
  const out = new Writable({
    write (chunk, encoding, cb) {
      if (ended || input.destroyed || input.write(chunk, encoding)) {
        cb()
        return
      }
      release = cb
      input.once('drain', () => {
        if (release === cb) {
          release = undefined
          cb()
        }
      })
    },
    final (cb) {
      if (!input.destroyed) {
        input.end()
      }
      done.then(() => {
        out.emit('end')
        cb()
      }, cb)
    },
    destroy (er, cb) {
      input.destroy(er ?? undefined)
      cb(er)
    },
  })
  input.on('error', () => {})
  done.then(() => settle(), settle)
  return out
}

// list reads the whole archive in end(), before end() returns: its callers
// use what onentry collected on the next line.
const list = (opt) => {
  const out = new EventEmitter()
  out.end = data => {
    try {
      for (const entry of tar.entriesSync(data)) {
        const body = () => Buffer.from(entry.bytes())
        entry.concat = async () => body()
        entry.resume = () => {}
        entry.on = (event, cb) => {
          if (event === 'data') {
            cb(body())
          } else if (event === 'end') {
            cb()
          }
          return entry
        }
        if (!opt.filter || opt.filter(entry.path, entry)) {
          opt.onentry?.(entry)
        }
      }
    } catch (er) {
      out.emit('error', er)
      return out
    }
    out.emit('end')
    return out
  }
  return out
}

module.exports = { c: create, create, x: extract, extract, t: list, list }
