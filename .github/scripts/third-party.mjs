#!/usr/bin/env node
// Lists the third-party software in THOR Lens release binaries: the Go modules
// that thorlens and thorlens-agents link, the C libraries they compile in
// through cgo, and the production npm packages of the embedded web interface.
//
// It fails when a licence is not in the allowlist of
// .github/third-party-licenses.json or cannot be told from a Go module's
// licence file. It writes the notices file that release archives carry and the
// binary serves, and completes the CycloneDX SBOM that cyclonedx-gomod writes
// for the Go side. It needs only Node.js and Go; run it from the repository
// root.
//
//   node .github/scripts/third-party.mjs --check
//   node .github/scripts/third-party.mjs --notices FILE [--target GOOS/GOARCH] [--version V]
//   node .github/scripts/third-party.mjs --sbom FILE --go-sbom FILE... --version V [--target GOOS/GOARCH]

import { execFileSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { parseArgs } from 'node:util'

const configPath = '.github/third-party-licenses.json'
const licenseFileName = /^(licen[cs]e|copying|unlicense)([.-].*)?$/i
const noticeFileName = /^(notice|patents)([.-].*)?$/i

const { values: args } = parseArgs({
  options: {
    check: { type: 'boolean', default: false },
    notices: { type: 'string' },
    sbom: { type: 'string' },
    'go-sbom': { type: 'string', multiple: true, default: [] },
    target: { type: 'string' },
    version: { type: 'string' },
  },
})
if (args.check === Boolean(args.notices || args.sbom)) {
  fail('Give either --check, which checks every release platform, or --notices FILE and --sbom FILE for one.')
}
if (args.sbom && (!args.version || args['go-sbom'].length === 0)) {
  fail('--sbom needs --version and at least one --go-sbom from cyclonedx-gomod.')
}

const config = JSON.parse(readFileSync(configPath, 'utf8'))
const allowed = new Set(config.allowed)
const problems = []

function fail(message) {
  console.error(message)
  process.exit(2)
}

function problem(message) {
  problems.push(message)
}

function go(goArgs, env = {}) {
  return execFileSync('go', goArgs, {
    encoding: 'utf8',
    env: { ...process.env, ...env },
    maxBuffer: 64 * 1024 * 1024,
    stdio: ['ignore', 'pipe', 'inherit'],
  })
}

// Go modules carry no licence metadata, so their licence files are matched
// against these texts. A licence file that matches none fails the check until
// the module has an entry in the config. The GNU licences are matched by their
// upper-case titles, because each one names the others in its text.
const licenseTexts = [
  ['AGPL', /GNU AFFERO GENERAL PUBLIC LICENSE/],
  ['LGPL', /GNU (LESSER|LIBRARY) GENERAL PUBLIC LICENSE/],
  ['GPL', /GNU GENERAL PUBLIC LICENSE/],
  ['SSPL-1.0', /Server Side Public License/i],
  ['BUSL-1.1', /Business Source License/i],
  ['Apache-2.0', /Apache License,? Version 2\.0/i],
  ['MPL-2.0', /Mozilla Public License,? (Version|v\.?) ?2\.0/i],
  ['MIT', /Permission is hereby granted, free of charge, to any person obtaining a copy/i],
  [
    'ISC',
    /Permission to use, copy, modify, and\/or distribute this software for any purpose with or without fee is hereby granted, provided that the above copyright notice and this permission notice appear in all copies/i,
  ],
  ['Unlicense', /This is free and unencumbered software released into the public domain/i],
]

// detectLicenses returns the licences found in text, in the order they first
// appear, so that the first is the module's main licence.
function detectLicenses(text) {
  const flat = text.replace(/\s+/g, ' ')
  const found = []
  for (const [id, pattern] of licenseTexts) {
    const match = pattern.exec(flat)
    if (match) found.push([match.index, id])
  }
  // BSD-3-Clause adds an endorsement clause to the BSD-2-Clause conditions.
  const bsd = /Redistribution and use in source and binary forms/gi
  for (let match; (match = bsd.exec(flat)); ) {
    const rest = flat.slice(match.index)
    const end = rest.search(/THIS SOFTWARE IS PROVIDED/i)
    const conditions = end < 0 ? rest.slice(0, 2000) : rest.slice(0, end)
    found.push([match.index, /to endorse or promote/i.test(conditions) ? 'BSD-3-Clause' : 'BSD-2-Clause'])
  }
  return [...new Set(found.sort((a, b) => a[0] - b[0]).map(([, id]) => id))]
}

// spdxAllowed evaluates an SPDX licence expression: OR needs one allowed
// side, AND needs both, and an exception after WITH is not checked.
function spdxAllowed(expression) {
  const tokens = expression.replace(/[()]/g, ' $& ').trim().split(/\s+/)
  let i = 0
  const atom = () => {
    const token = tokens[i++]
    if (token === '(') {
      const value = or()
      if (tokens[i++] !== ')') throw new Error(`unbalanced parentheses in "${expression}"`)
      return value
    }
    if (!token || ['AND', 'OR', 'WITH', ')'].includes(token)) {
      throw new Error(`cannot read "${expression}"`)
    }
    if (tokens[i] === 'WITH') i += 2
    return allowed.has(token.replace(/\+$/, ''))
  }
  const and = () => {
    let value = atom()
    while (tokens[i] === 'AND') {
      i++
      const right = atom()
      value = value && right
    }
    return value
  }
  const or = () => {
    let value = and()
    while (tokens[i] === 'OR') {
      i++
      const right = and()
      value = value || right
    }
    return value
  }
  const value = or()
  if (i !== tokens.length) throw new Error(`cannot read "${expression}"`)
  return value
}

function licenseFiles(dir) {
  return readdirSync(dir, { withFileTypes: true })
    .filter((entry) => entry.isFile() && (licenseFileName.test(entry.name) || noticeFileName.test(entry.name)))
    .map((entry) => entry.name)
    .sort()
    .map((name) => ({
      name,
      text: readFileSync(path.join(dir, name), 'utf8'),
      isLicense: licenseFileName.test(name),
    }))
}

function hostTarget() {
  const [goos, goarch] = go(['env', 'GOOS', 'GOARCH']).trim().split(/\s+/)
  return `${goos}/${goarch}`
}

// goModules returns the modules linked into the release binaries for target,
// with cgo enabled as in the release build.
function goModules(target) {
  const [goos, goarch] = target.split('/')
  const format =
    '{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}' +
    '{{with .Replace}}\t{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}{{end}}'
  const output = go(['list', '-deps', '-f', format, ...config.go.packages], {
    GOOS: goos,
    GOARCH: goarch,
    CGO_ENABLED: '1',
  })
  const modules = new Map()
  for (const line of output.split('\n')) {
    if (!line) continue
    const [modulePath, version, dir, replacePath, replaceVersion, replaceDir] = line.split('\t')
    modules.set(modulePath, {
      path: modulePath,
      version: replacePath ? `${version} => ${replacePath} ${replaceVersion}`.trim() : version,
      dir: replacePath ? replaceDir : dir,
    })
  }
  return modules
}

function goComponents(target) {
  const modules = goModules(target)
  const components = [
    {
      ecosystem: 'go',
      name: 'Go standard library',
      version: go(['env', 'GOVERSION']).trim(),
      licenses: ['BSD-3-Clause'],
      files: licenseFiles(go(['env', 'GOROOT']).trim()),
    },
  ]
  for (const mod of [...modules.values()].sort((a, b) => a.path.localeCompare(b.path))) {
    const label = `${mod.path} ${mod.version}`
    if (!mod.dir || !existsSync(mod.dir)) {
      problem(`${label}: the module is not in the module cache; run go mod download`)
      continue
    }
    const entry = config.go.modules[mod.path]
    let files = licenseFiles(mod.dir)
    let licenses
    if (entry) {
      if (entry.version !== mod.version) {
        problem(`${label}: ${configPath} describes ${entry.version}; check this version's licence and update the entry`)
      }
      if (entry.file) {
        let text = readFileSync(path.join(mod.dir, entry.file), 'utf8')
        const start = entry.from ? text.indexOf(entry.from) : 0
        if (start < 0) problem(`${label}: "${entry.from}" is no longer in ${entry.file}; update ${configPath}`)
        text = text.slice(Math.max(start, 0))
        files = [...files, { name: entry.file, text, isLicense: true }]
      }
      licenses = [entry.license]
    } else {
      const texts = files.filter((file) => file.isLicense)
      licenses = detectLicenses(texts.map((file) => file.text).join('\n'))
      if (texts.length === 0) {
        problem(`${label}: the module has no licence file; name its licence in ${configPath}`)
      } else if (licenses.length === 0) {
        problem(`${label}: the licence in ${texts.map((file) => file.name).join(', ')} is not recognised; name it in ${configPath}`)
      }
    }
    components.push({ ecosystem: 'go', name: mod.path, version: mod.version, licenses, files })
  }

  for (const entry of config.go.embedded) {
    const mod = modules.get(entry.module)
    if (!mod?.dir || !existsSync(mod.dir)) continue
    if (entry.moduleVersion && entry.moduleVersion !== mod.version) {
      problem(
        `${entry.name}: ${configPath} describes the copy in ${entry.module} ${entry.moduleVersion}, but ${mod.version} is linked; ` +
          `check the ${entry.name} version and licence it embeds and update the entry`,
      )
    }
    let version = entry.version
    if (entry.versionFile) {
      const match = new RegExp(entry.versionPattern).exec(readFileSync(path.join(mod.dir, entry.versionFile), 'utf8'))
      if (!match) problem(`${entry.name}: no version found in ${entry.module}/${entry.versionFile}; update ${configPath}`)
      version = match?.[1] ?? 'unknown'
    }
    const files = entry.file
      ? [{ name: entry.file, text: readFileSync(path.join(mod.dir, entry.file), 'utf8'), isLicense: true }]
      : [{ name: 'Licence', text: entry.text, isLicense: true }]
    components.push({
      ecosystem: 'c',
      name: entry.name,
      version,
      via: `${mod.path} ${mod.version}`,
      viaModule: mod,
      licenses: [entry.license],
      files,
      note: entry.note,
      purl: entry.purl ?? `pkg:generic/${entry.name.toLowerCase()}@${version}`,
      cpe: entry.cpe ?? entry.cpeTemplate?.replace('{version}', version),
    })
  }
  return components
}

function packageLicense(entry, dir) {
  let declared = entry.license
  if (declared === undefined && existsSync(path.join(dir, 'package.json'))) {
    const manifest = JSON.parse(readFileSync(path.join(dir, 'package.json'), 'utf8'))
    declared = manifest.license ?? manifest.licenses
  }
  // Older packages declare { type } objects or a list of them.
  const list = Array.isArray(declared) ? declared : declared === undefined ? [] : [declared]
  const ids = list.map((item) => (typeof item === 'string' ? item : item?.type)).filter(Boolean)
  if (ids.length === 0) return undefined
  return ids.length === 1 ? ids[0] : `(${ids.join(' OR ')})`
}

// packageOrigin names the author and source of a package that ships no licence
// file, from its package.json.
function packageOrigin(dir) {
  const manifest = JSON.parse(readFileSync(path.join(dir, 'package.json'), 'utf8'))
  const author = typeof manifest.author === 'string' ? manifest.author : manifest.author?.name
  const repository = typeof manifest.repository === 'string' ? manifest.repository : manifest.repository?.url
  const parts = [
    author && `author: ${author.replace(/\s*[<(].*$/, '')}`,
    repository && `source: ${repository.replace(/^git\+/, '')}`,
  ].filter(Boolean)
  return parts.length ? `Its package.json names the ${parts.join(', ')}.` : undefined
}

// npmPackages returns the production packages of the web interface from its
// lockfile, without the packages that only the build and tests use.
function npmPackages(needTexts) {
  const dir = config.npm.directory
  const lock = JSON.parse(readFileSync(path.join(dir, 'package-lock.json'), 'utf8'))
  const keys = new Set(Object.keys(lock.packages).filter((key) => key && !lock.packages[key].dev && !lock.packages[key].link))
  const packages = []
  for (const key of [...keys].sort()) {
    const entry = lock.packages[key]
    const name = entry.name ?? key.slice(key.lastIndexOf('node_modules/') + 'node_modules/'.length)
    const packageDir = path.join(dir, key)
    const installed = existsSync(packageDir)
    if (needTexts && !installed) {
      problem(`${dir}/${key} is not installed; run npm ci in ${dir} first`)
    }
    const license = packageLicense(entry, packageDir)
    const label = `${name} ${entry.version}`
    if (!license) {
      problem(`${label} (npm): the package declares no licence`)
    } else {
      try {
        if (!spdxAllowed(license)) problem(`${label} (npm): ${license} is not in the allowlist of ${configPath}`)
      } catch (error) {
        problem(`${label} (npm): ${error.message}`)
      }
    }
    const dependencies = Object.keys({ ...entry.dependencies, ...entry.optionalDependencies, ...entry.peerDependencies })
      .map((dependency) => resolveNpm(key, dependency, keys))
      .filter(Boolean)
    const files = installed ? licenseFiles(packageDir) : []
    packages.push({
      ecosystem: 'npm',
      key,
      name,
      version: entry.version,
      licenses: license ? [license] : [],
      files,
      note: installed && files.length === 0 ? packageOrigin(packageDir) : undefined,
      integrity: entry.integrity,
      resolved: entry.resolved,
      dependencies,
    })
  }
  const root = lock.packages['']
  const rootDependencies = Object.keys(root.dependencies ?? {})
    .map((dependency) => resolveNpm('', dependency, keys))
    .filter(Boolean)
  return { root: { name: root.name ?? lock.name, version: root.version ?? lock.version, dependencies: rootDependencies }, packages }
}

// resolveNpm finds the lockfile key that a require of dependency from the
// package at key loads, the way Node.js searches node_modules directories.
function resolveNpm(key, dependency, keys) {
  let base = key
  for (;;) {
    const candidate = `${base ? `${base}/` : ''}node_modules/${dependency}`
    if (keys.has(candidate)) return candidate
    if (!base) return null
    const parent = base.lastIndexOf('/node_modules/')
    base = parent < 0 ? '' : base.slice(0, parent)
  }
}

function checkGoLicenses(components) {
  for (const component of components) {
    for (const license of component.licenses) {
      if (!allowed.has(license)) {
        problem(`${component.name} ${component.version}: ${license} is not in the allowlist of ${configPath}`)
      }
    }
  }
}

function writeNotices(file, target, goSide, web) {
  const go = goSide.filter((component) => component.ecosystem === 'go')
  const c = goSide.filter((component) => component.ecosystem === 'c')
  const title = `Third-party software in THOR Lens${args.version ? ` ${args.version}` : ''} for ${target}`
  const lines = [
    title,
    '='.repeat(title.length),
    '',
    'THOR Lens is licensed under the GNU General Public License v3.0 (see',
    'LICENSE). The thorlens and thorlens-agents binaries contain the',
    'third-party software listed below, each under its own licence. The',
    'licence texts and notices follow the list.',
    '',
    `Go modules linked into the binaries (${go.length}):`,
    ...go.map((component) => `  ${component.name} ${component.version}  ${component.licenses.join(', ')}`),
    '',
    `C libraries compiled into thorlens (${c.length}):`,
    ...c.map((component) => `  ${component.name} ${component.version}  ${component.licenses.join(', ')}  (through ${component.via})`),
    '',
    `Packages in the web interface (${web.packages.length}):`,
    ...web.packages.map((component) => `  ${component.name} ${component.version}  ${component.licenses.join(', ')}`),
  ]
  const seen = new Map()
  for (const component of [...go, ...c, ...web.packages]) {
    const heading = `${component.name} ${component.version} (${component.licenses.join(', ') || 'no licence declared'})`
    lines.push('', '-'.repeat(72), heading, '-'.repeat(72))
    if (component.via) lines.push(`Compiled in through ${component.via}. ${component.note ?? ''}`.trim(), '')
    if (component.files.length === 0) {
      lines.push(`The package ships no licence file. ${component.note ?? ''}`.trim())
    }
    for (const licenseFile of component.files) {
      const text = licenseFile.text.replace(/\r\n/g, '\n').trim()
      const owner = seen.get(text)
      if (owner) {
        lines.push(`${licenseFile.name}: the same text as for ${owner} above.`)
        continue
      }
      seen.set(text, `${component.name} ${component.version}`)
      lines.push(`${licenseFile.name}:`, '', text, '')
    }
  }
  writeFileSync(file, `${lines.join('\n').trimEnd()}\n`)
}

function mergeDependency(bom, ref, dependsOn) {
  bom.dependencies ??= []
  let entry = bom.dependencies.find((dependency) => dependency.ref === ref)
  if (!entry) {
    entry = { ref, dependsOn: [] }
    bom.dependencies.push(entry)
  }
  entry.dependsOn ??= []
  for (const dependency of dependsOn) {
    if (!entry.dependsOn.includes(dependency)) entry.dependsOn.push(dependency)
  }
}

function licenseChoice(licenses) {
  if (licenses.length === 1 && /[ ()]/.test(licenses[0])) return [{ expression: licenses[0] }]
  return licenses.map((id) => ({ license: { id } }))
}

function npmPurl(name, version) {
  return `pkg:npm/${name.replace(/^@/, '%40')}@${version}`
}

// writeSbom merges the CycloneDX documents that cyclonedx-gomod wrote for
// each binary and adds what it cannot see: the Go modules' licences, the C
// libraries compiled in, and the web interface's packages.
function writeSbom(file, goSide, web) {
  const [bom, ...others] = args['go-sbom'].map((input) => JSON.parse(readFileSync(input, 'utf8')))
  bom.components ??= []
  const refs = new Set(bom.components.map((component) => component['bom-ref']))
  const addComponent = (component) => {
    if (refs.has(component['bom-ref'])) return
    refs.add(component['bom-ref'])
    bom.components.push(component)
  }
  for (const other of others) {
    // The other binary, such as thorlens-agents, becomes a component.
    addComponent({ ...other.metadata.component, version: args.version })
    for (const component of other.components ?? []) addComponent(component)
    for (const dependency of other.dependencies ?? []) mergeDependency(bom, dependency.ref, dependency.dependsOn ?? [])
  }

  const root = bom.metadata.component
  root.version = args.version
  const goLicenses = new Map(
    goSide.filter((component) => component.ecosystem === 'go').map((component) => [`${component.name}@${component.version}`, component.licenses]),
  )
  const standardLibrary = goSide.find((component) => component.name === 'Go standard library')
  for (const component of bom.components) {
    const licenses =
      component.name === 'std' ? standardLibrary.licenses : goLicenses.get(`${component.name}@${component.version}`)
    if (licenses?.length && !component.licenses) component.licenses = licenseChoice(licenses)
  }

  for (const library of goSide.filter((component) => component.ecosystem === 'c')) {
    addComponent({
      'bom-ref': library.purl,
      type: 'library',
      name: library.name,
      version: library.version,
      description: `Compiled into thorlens through ${library.via}.`,
      licenses: licenseChoice(library.licenses),
      purl: library.purl,
      ...(library.cpe ? { cpe: library.cpe } : {}),
    })
    const module = bom.components.find(
      (component) => component.name === library.viaModule.path && component.version === library.viaModule.version,
    )
    mergeDependency(bom, module?.['bom-ref'] ?? root['bom-ref'], [library.purl])
  }

  const webRef = npmPurl(web.root.name, web.root.version)
  addComponent({
    'bom-ref': webRef,
    type: 'application',
    name: web.root.name,
    version: web.root.version,
    description: 'Web interface embedded in thorlens',
    purl: webRef,
  })
  mergeDependency(bom, root['bom-ref'], [webRef])
  const refByKey = new Map(web.packages.map((pkg) => [pkg.key, npmPurl(pkg.name, pkg.version)]))
  mergeDependency(bom, webRef, web.root.dependencies.map((key) => refByKey.get(key)))
  for (const pkg of web.packages) {
    const ref = refByKey.get(pkg.key)
    addComponent({
      'bom-ref': ref,
      type: 'library',
      name: pkg.name,
      version: pkg.version,
      ...(pkg.licenses.length ? { licenses: licenseChoice(pkg.licenses) } : {}),
      purl: ref,
      ...(pkg.integrity
        ? {
            hashes: pkg.integrity.split(/\s+/).map((integrity) => {
              const [alg, digest] = integrity.split('-')
              return { alg: alg.replace(/^sha/, 'SHA-'), content: Buffer.from(digest, 'base64').toString('hex') }
            }),
          }
        : {}),
      ...(pkg.resolved ? { externalReferences: [{ type: 'distribution', url: pkg.resolved }] } : {}),
    })
    mergeDependency(bom, ref, pkg.dependencies.map((key) => refByKey.get(key)))
  }

  bom.serialNumber = `urn:uuid:${randomUUID()}`
  bom.metadata.timestamp = new Date().toISOString()
  // cyclonedx-gomod lists itself in the tools array of CycloneDX 1.4; newer
  // documents use an object with components.
  const toolName = 'thor-lens/.github/scripts/third-party.mjs'
  if (Array.isArray(bom.metadata.tools)) {
    bom.metadata.tools.push({ name: toolName })
  } else {
    bom.metadata.tools ??= {}
    bom.metadata.tools.components ??= []
    bom.metadata.tools.components.push({ type: 'application', name: toolName })
  }
  writeFileSync(file, `${JSON.stringify(bom, null, 2)}\n`)
}

const targets = args.check ? config.go.targets : [args.target ?? hostTarget()]
const web = npmPackages(Boolean(args.notices))
let goSide = []
for (const target of targets) {
  goSide = goComponents(target)
  checkGoLicenses(goSide)
}

if (problems.length > 0) {
  const prefix = process.env.GITHUB_ACTIONS === 'true' ? '::error::' : ''
  const messages = [...new Set(problems)]
  for (const message of messages) console.error(`${prefix}${message}`)
  console.error(`${messages.length} third-party licence problem(s); see ${configPath}.`)
  process.exit(1)
}
if (args.notices) writeNotices(args.notices, targets[0], goSide, web)
if (args.sbom) writeSbom(args.sbom, goSide, web)
if (args.check) {
  const counts = {}
  for (const component of [...goSide, ...web.packages]) {
    for (const license of component.licenses) counts[license] = (counts[license] ?? 0) + 1
  }
  console.log(
    `Third-party licences allowed for ${targets.join(', ')}: ${goSide.length} Go and C components ` +
      `(as linked for ${targets.at(-1)}) and ${web.packages.length} web packages; ` +
      Object.entries(counts)
        .sort((a, b) => b[1] - a[1])
        .map(([license, count]) => `${license} ${count}`)
        .join(', '),
  )
}
