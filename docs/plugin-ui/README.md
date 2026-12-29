# Plugin front ends

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned: nothing on this page is on main yet.

## Scope

How a plugin's screens reach a user. The plugin ships a web application in its package; the host serves it from the plugin's own origin and a console frames it. The bridge, the design tokens and the optional kit make it look and navigate like the console; the origin, the sandbox and the token keep it apart.

## Acceptance

This feature is done when all of the following hold.

A plugin's front end is its own web application, built with anything, carried in its signed package and served by the host from an origin of the plugin's own. A console shows it in a sandboxed frame and exchanges only the fixed bridge messages with it: hello, theme, size, title, route, navigate. Our own plugins and an outside publisher's take the same path; no plugin script runs in a console's origin

The origin is a host name of the plugin's own on a content domain, a setting of the deployment kept apart from every console's host name; it is refused when it is a console's host, under one or over one. The platform issues the certificate and publishes the name (`trusted-domains`, `dns`). Every response carries the `sandbox` content security policy. A deployment with no content domain serves no plugin front end

The frame's calls carry a short-lived token scoped to the plugin's grant and the signed-in user, never the console's session, and each call is authorized twice at the host (`plugin-call-context`). The origin's content security policy allows scripts and connections to that origin only; the frame cannot navigate the top window or draw outside itself; a method marked destructive in its proto is refused without a confirmation the console itself draws, naming the plugin; each file served is checked against the package's hash list

The console's design tokens are sent as CSS variables on load and on theme change; the kit of framework-neutral web components on those tokens is optional; a standalone shell speaks the same bridge, so a plugin and its front end run with no console checkout

The bridge and the serving rules are the extension host contract ([plugin-host/engineering.md](../plugin-host/engineering.md) §9)

Acceptance: one reference screen renders with the console's theme, deep links and the back button in the quicbaas console and in the standalone shell; tests show the frame refused a script from another origin, a connection to another origin, a message of an undeclared type and a destructive call without the console's confirmation

Seams: go-trusted-platform `plugin-console` shows the same frame in the platform console and proves it there; the frame is drawn once, in the repository `console-kit`; go-qrdb `plugin-contract` (the method option that marks a method destructive)

Depends on `plugin-manifest`, `plugin-host`, `plugin-capabilities`, `plugin-lifecycle`, `plugin-call-context`, `plugin-kit`, `trusted-domains` and `dns`

Plan: [plans/3815.md](../plans/3815.md)
