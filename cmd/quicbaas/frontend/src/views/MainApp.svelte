<!--
  Copyright (c) 2025 Jeremy Hahn
  Copyright (c) 2025 Automate The Things, LLC

  This file is part of go-quicbaas.

  go-quicbaas is dual-licensed:

  1. GNU Affero General Public License v3.0 (AGPL-3.0)
     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html

  2. Commercial License
     Contact licensing@automatethethings.com for commercial licensing options.
-->

<!--
  MainApp is the top-level application shell: header, collapsible sidebar,
  and content area. It owns the auto-refresh polling loop for orchestration
  data and delegates all view rendering to purpose-built child components.
-->
<script lang="ts">
  import {
    navStore,
    navigate,
    toggleSidebar,
    type ViewID,
  } from '../stores/navigation.svelte.ts';
  import { themeStore, toggleTheme } from '../stores/theme.svelte.ts';
  import { connectionStore } from '../stores/connection.svelte.ts';
  import {
    orchestratorStore,
    setActiveTenant,
    startOrchestratorPolling,
    followJobRoute,
    readyScope,
  } from '../stores/orchestrator.svelte.ts';
  import { syncActiveJobStreams, stopAllJobStreams } from '../stores/job-events.svelte.ts';
  import { attentionStore, refreshAttention } from '../stores/attentionStore.svelte.ts';
  import { onDestroy, onMount, untrack } from 'svelte';
  import { showToast } from '../stores/toast.svelte.ts';

  // Views
  import SystemDashboard from './SystemDashboard.svelte';
  import OrchestratorDashboard from './orchestrator/OrchestratorDashboard.svelte';
  import JobsView from './orchestrator/JobsView.svelte';
  import JobDetailView from './orchestrator/JobDetailView.svelte';
  import FleetNodeDetailView from './orchestrator/FleetNodeDetailView.svelte';
  import TasksView from './orchestrator/TasksView.svelte';
  import AttentionView from './orchestrator/AttentionView.svelte';
  import AttentionBanner from '../components/orchestrator/AttentionBanner.svelte';
  import TaskDetailView from './orchestrator/TaskDetailView.svelte';
  import WorkflowsView from './orchestrator/WorkflowsView.svelte';
  import EventStreamView from './orchestrator/EventStreamView.svelte';
  import CostView from './orchestrator/CostView.svelte';
  import InferenceView from './orchestrator/InferenceView.svelte';
  import ProjectsView from './orchestrator/ProjectsView.svelte';
  import AccountsView from './orchestrator/AccountsView.svelte';
  import AgentsView from './orchestrator/AgentsView.svelte';
  import PromptsView from './orchestrator/PromptsView.svelte';
  import ComingSoon from './ComingSoon.svelte';
  import LoginView from './orchestrator/LoginView.svelte';
  import RegisterView from './orchestrator/RegisterView.svelte';

  // DATA views
  import KVStoreView from './data/KVStoreView.svelte';
  import ParametersView from './data/ParametersView.svelte';
  import VectorsView from './data/VectorsView.svelte';
  import TimeSeriesView from './data/TimeSeriesView.svelte';
  import ObjectsView from './data/ObjectsView.svelte';

  // AI/ML views
  import RAGView from './ai/RAGView.svelte';
  import EmbeddingsView from './ai/EmbeddingsView.svelte';

  // ASYNC views
  import MessagingView from './async/MessagingView.svelte';
  import SchedulerView from './async/SchedulerView.svelte';

  // SECURITY views
  import IAMView from './security/IAMView.svelte';
  import InviteActivateView from './security/InviteActivateView.svelte';
  import KMSView from './security/KMSView.svelte';
  import XKMSKeysView from './security/XKMSKeysView.svelte';
  import SecretsView from './security/SecretsView.svelte';
  import CertificatesView from './security/CertificatesView.svelte';
  import TrustView from './security/TrustView.svelte';
  import CryptoView from './security/CryptoView.svelte';
  import DEKView from './security/DEKView.svelte';
  import DynamicSecretsView from './security/DynamicSecretsView.svelte';
  import BarrierView from './security/BarrierView.svelte';
  import TenantBarrierView from './security/TenantBarrierView.svelte';
  import CeremonyView from './security/CeremonyView.svelte';
  import BootstrapView from './security/BootstrapView.svelte';
  import SSHKeysView from './security/SSHKeysView.svelte';
  import AttestationView from './security/AttestationView.svelte';
  import OAuthAppsView from './security/OAuthAppsView.svelte';
  import IdentityProvidersView from './security/IdentityProvidersView.svelte';
  import PolicyTesterView from './security/PolicyTesterView.svelte';
  import ImpersonationView from './security/ImpersonationView.svelte';
  import IAMAuditView from './security/IAMAuditView.svelte';

  // CLUSTER views
  import ClusterDashboard from './cluster/ClusterDashboard.svelte';
  import NodesView from './cluster/NodesView.svelte';
  import BackupView from './cluster/BackupView.svelte';
  import CacheView from './cluster/CacheView.svelte';
  import ConnectionView from './settings/ConnectionView.svelte';

  // New session management views
  import SessionList from '../components/orchestrator/SessionList.svelte';
  import SessionDetail from '../components/orchestrator/SessionDetail.svelte';
  import FleetList from '../components/orchestrator/FleetList.svelte';
  import {
    routerStore,
    routeLogin,
    routeJobDetail,
    routeFleetNode,
  } from '../stores/router.svelte.ts';
  import { sessionStore, refreshSessions, resolveSession } from '../stores/sessionStore.svelte.ts';
  import type { SessionStatusResponse } from '@quicbaas/sdk';
  import {
    authStore,
    validateSession,
    setUnauthenticated,
    setAuthStatus,
    readAuthToken,
  } from '../stores/auth.svelte.ts';
  import { tenantOptionsOf, withRequiredTenants, type TenantOption } from '../lib/tenantOptions.ts';
  import { fleetStore, refreshFleet } from '../stores/fleetStore.svelte.ts';
  import { isWailsRuntime } from '@quicbaas/sdk';
  import { getSDKClient, getOriginSDKClient } from '../stores/sdkClient.ts';

  // Components
  import StatusBadge from '../components/core/StatusBadge.svelte';

  // Icons
  import {
    LayoutDashboard,
    Workflow,
    Terminal,
    ClipboardList,
    Radio,
    DollarSign,
    Database,
    Sparkles,
    TrendingUp,
    Package,
    Brain,
    Cpu,
    MessageSquare,
    Clock,
    Shield,
    Key,
    EyeOff,
    Lock,
    LockKeyhole,
    Server,
    ServerCog,
    Network,
    HardDrive,
    Settings,
    Sun,
    Moon,
    Menu,
    ChevronLeft,
    KeyRound,
    FolderKanban,
    UserCog,
    Bot,
    FileText,
    Users,
    Compass,
    LogIn,
    LogOut,
    FileBadge,
    ShieldCheck,
    Binary,
    KeySquare,
    Timer,
    Inbox,
    BadgeCheck,
    AppWindow,
    Fingerprint,
    FlaskConical,
    ScrollText,
    SlidersHorizontal,
    Gauge,
  } from 'lucide-svelte';

  // ---------------------------------------------------------------------------
  // Sidebar navigation definition
  // ---------------------------------------------------------------------------

  // Lucide icons are SvelteComponentTyped classes, which are not directly
  // assignable to Svelte 5's Component type. Use a permissive constructible
  // type that satisfies both old and new Svelte component patterns.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  type NavIcon = new (...args: any[]) => any;

  interface NavItem {
    id: ViewID;
    label: string;
    icon: NavIcon;
    implemented: boolean;
  }

  interface NavSection {
    title: string;
    items: NavItem[];
  }

  // FACTORY_CRUMB is the parent breadcrumb every Software Factory route
  // shares. The section is renamed on the user-facing surface only: the
  // 'orchestration' ViewID, the #/orchestration hash and the orchestrator
  // store keep their identifiers.
  const FACTORY_CRUMB = 'Software Factory';

  const navSections: NavSection[] = [
    {
      title: 'Overview',
      items: [
        // Three sections each own a landing page: OVERVIEW > Overview,
        // SOFTWARE FACTORY > Dashboard, CLUSTER > Cluster. The section
        // heading carries the context, so the item says what the page is
        // (owner ruling 2026-09-11); an item repeating its own section read
        // as a second product name rather than a page.
        { id: 'dashboard', label: 'Overview', icon: LayoutDashboard, implemented: true },
        { id: 'attention', label: 'Needs you', icon: Inbox, implemented: true },
      ],
    },
    {
      title: 'Software factory',
      items: [
        { id: 'orchestration', label: 'Dashboard',        icon: Workflow,  implemented: true },
        { id: 'jobs',          label: 'Jobs',         icon: Cpu,           implemented: true },
        { id: 'fleet',         label: 'Fleet',        icon: ServerCog,     implemented: true },
        { id: 'sessions',      label: 'Sessions',     icon: Terminal,      implemented: true },
        { id: 'tasks',         label: 'Tasks',        icon: ClipboardList, implemented: true },
        { id: 'workflows',     label: 'Workflows',    icon: Workflow,      implemented: true },
        { id: 'events',        label: 'Live Events',  icon: Radio,         implemented: true },
        { id: 'costs',         label: 'Cost Tracking',icon: DollarSign,    implemented: true },
        { id: 'inference',     label: 'Inference',    icon: Sparkles,      implemented: true },
        { id: 'projects',      label: 'Projects',     icon: FolderKanban,  implemented: true },
        { id: 'accounts',      label: 'Accounts',     icon: UserCog,       implemented: true },
        { id: 'agents',        label: 'Agents',       icon: Bot,           implemented: true },
        { id: 'prompts',       label: 'Prompts',      icon: FileText,      implemented: true },
      ],
    },
    {
      title: 'Data',
      items: [
        { id: 'kv',         label: 'KV Store',    icon: Database,   implemented: true },
        { id: 'parameters', label: 'Parameters',  icon: SlidersHorizontal, implemented: true },
        { id: 'vectors',    label: 'Vectors',     icon: Sparkles,   implemented: true },
        { id: 'timeseries', label: 'Time-Series', icon: TrendingUp, implemented: true },
        { id: 'objects',    label: 'Objects',     icon: Package,    implemented: true },
      ],
    },
    {
      title: 'AI/ML',
      items: [
        { id: 'rag',        label: 'RAG',        icon: Brain, implemented: true },
        { id: 'embeddings', label: 'Embeddings', icon: Cpu,   implemented: true },
      ],
    },
    {
      title: 'Async',
      items: [
        { id: 'messaging',  label: 'Messaging',  icon: MessageSquare, implemented: true },
        { id: 'scheduler',  label: 'Scheduler',  icon: Clock,         implemented: true },
      ],
    },
    {
      title: 'Security',
      items: [
        { id: 'iam',       label: 'IAM',       icon: Shield,   implemented: true },
        { id: 'kms',       label: 'KMS',       icon: Key,      implemented: true },
        { id: 'xkms-keys', label: 'Key Store', icon: KeySquare, implemented: true },
        { id: 'secrets',   label: 'Secrets',   icon: EyeOff,   implemented: true },
        { id: 'certificates', label: 'Certificates', icon: FileBadge,  implemented: true },
        { id: 'trust',     label: 'Trust',     icon: ShieldCheck, implemented: true },
        { id: 'crypto',    label: 'Crypto Console', icon: Binary, implemented: true },
        { id: 'dek',       label: 'DEKs',      icon: KeySquare, implemented: true },
        { id: 'dynamic-secrets', label: 'Dynamic Secrets', icon: Timer, implemented: true },
        { id: 'barrier',   label: 'Barrier',   icon: Lock,     implemented: true },
        { id: 'tenant-barrier', label: 'Tenant Barrier', icon: LockKeyhole, implemented: true },
        { id: 'ceremony',  label: 'Ceremony',  icon: Users,    implemented: true },
        { id: 'bootstrap', label: 'Bootstrap', icon: Compass,  implemented: true },
        { id: 'ssh-keys',  label: 'SSH Keys',  icon: KeyRound, implemented: true },
        // Withheld until login and revocation share one session lifecycle:
        // revoking these records does not end a login's access or refresh tokens.
        { id: 'my-sessions', label: 'My Sessions', icon: Timer, implemented: false },
        { id: 'attestation', label: 'Attestation', icon: BadgeCheck, implemented: true },
        { id: 'oauth-apps', label: 'OAuth Apps', icon: AppWindow, implemented: true },
        { id: 'identity-providers', label: 'Identity Providers', icon: Fingerprint, implemented: true },
        { id: 'policy-tester', label: 'Policy Tester', icon: FlaskConical, implemented: true },
        { id: 'impersonation', label: 'Impersonation', icon: UserCog, implemented: true },
        { id: 'iam-audit', label: 'IAM Audit', icon: ScrollText, implemented: true },
      ],
    },
    {
      title: 'Cluster',
      items: [
        { id: 'cluster', label: 'Cluster',   icon: Server,    implemented: true },
        { id: 'nodes',   label: 'Nodes',     icon: Network,   implemented: true },
        { id: 'backup',  label: 'Backup',    icon: HardDrive, implemented: true },
        { id: 'cache',   label: 'Cache',     icon: Gauge,     implemented: true },
      ],
    },
    {
      title: 'Settings',
      items: [
        { id: 'connection', label: 'Connection', icon: Settings, implemented: true },
      ],
    },
  ];

  // These pages call the SDK's iam, attestation or xkms clients, which the
  // desktop (Wails) transport does not provide. On desktop they are disabled
  // in the navigation and a direct route shows a notice instead of a broken
  // page.
  const WEB_ONLY_VIEWS: ReadonlySet<string> = new Set([
    'my-sessions', 'attestation', 'oauth-apps', 'identity-providers',
    'policy-tester', 'impersonation', 'iam-audit', 'xkms-keys',
  ]);
  const desktopRuntime = isWailsRuntime();
  function available(item: NavItem): boolean {
    return item.implemented && !(desktopRuntime && WEB_ONLY_VIEWS.has(item.id));
  }

  // ---------------------------------------------------------------------------
  // Orchestrator polling — single poller for all orchestrator resources.
  // startOrchestratorPolling() fires every 30 s with stale-while-revalidate
  // (15 s freshness window) and pauses when the tab is hidden.
  //
  // Gated on authStore.status === 'authenticated', not merely "this effect
  // ran": MainApp mounts on EVERY route, including the public ones (/login,
  // /register, /invite-activate), and this effect ran unconditionally on
  // every one of them — so the poller fired every 30 s with no session at
  // all, every "Authorization" header omitted because there was no token to
  // attach, every request refused with "authorization header is missing"
  // (go-quicbaas UI-login-refused investigation, 2026-09-25: reproduced live
  // on the invite page, before any login). The same gap meant polling that
  // was already running when a session ENDED — expiry, a rejected renewal,
  // an explicit sign-out — kept firing every 30 s afterwards with no token,
  // producing exactly the same log line for as long as the tab stayed open.
  // Reading authStore.status here (the same reactive getter authStatus below
  // already proves works across this module boundary) makes the effect
  // re-run on every transition: Svelte tears down the previous poller/interval
  // via the cleanup below before the new run decides whether to start again.
  // ---------------------------------------------------------------------------

  $effect(() => {
    if (authStore.status !== 'authenticated') return;
    const stopPolling = startOrchestratorPolling();
    // The orchestrator poller covers orchestratorStore.{jobs,agents,sessions,tasks}
    // but the standalone fleetStore and sessionStore (used by FleetList, SpawnDialog,
    // SessionList, etc.) need their own refresh ticks. The attention inbox
    // rides the same tick: the nav badge and the banner both need a count
    // that is not a page-view away from current.
    void refreshFleet();
    void refreshSessions();
    void refreshAttention();
    const auxInterval = setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return;
      void refreshFleet();
      void refreshSessions();
      void refreshAttention();
    }, 30_000);
    return () => {
      clearInterval(auxInterval);
      stopPolling();
    };
  });

  // Live job events. The poller above refreshes the job list; this effect
  // keeps one event stream open per running job in that list, so Live Events
  // and the dashboard fill in between polls rather than every 30 s. It is
  // deliberately a second effect: reading the job list inside the poller's
  // effect would tear down and restart the poller on every list change.
  //
  // The reconciliation is incremental, so it must NOT be undone on each re-run
  // — a cleanup here would close and reopen every stream whenever a poll
  // returned. Release happens once, when the shell itself goes away.
  $effect(() => {
    syncActiveJobStreams(orchestratorStore.activeTenantID, orchestratorStore.jobs);
  });

  onDestroy(() => { stopAllJobStreams(); });

  // ---------------------------------------------------------------------------
  // Active-tenant switcher options. This is a POST-auth control, so it reads the
  // AUTHORIZED tenant listing (client.iam.listTenants -> GET /api/v1/tenants),
  // which the server gates on tenants:list. The old source — the anonymous
  // /api/v1/iam/tenants/public endpoint — was deleted: it disclosed every
  // tenant's namespace to unauthenticated callers.
  //
  // listTenants only ever ADDS entries. It is a discovery call for principals
  // permitted to see other tenants, not the definition of the list: a
  // tenant-scoped operator is (correctly) refused it, and letting that refusal
  // decide the options is what left them looking at somebody else's tenant with
  // no way back to their own (go-quicbaas#309). The session's own tenant is
  // therefore always present and always selectable, whatever the call answers.
  // ---------------------------------------------------------------------------
  let discoveredTenants = $state<TenantOption[]>([]);

  // Both the active tenant and the session tenant must appear; the session's
  // own tenant heads the list.
  const tenantOptions = $derived(
    withRequiredTenants(discoveredTenants, [orchestratorStore.activeTenantID, authStore.tenantID]),
  );

  $effect(() => {
    // Read synchronously so the effect re-runs when the session changes: the
    // tenants a principal may enumerate are a property of who is signed in, not
    // of this component's lifetime. (Reading it after an await would register no
    // dependency and the list would stay whatever the first session saw.)
    const forSession = authStore.sessionKey;
    // Clear first. An answer for the OUTGOING principal must never be what a new
    // one sees while their own request is still in flight.
    discoveredTenants = [];
    void (async () => {
      try {
        const client = await getSDKClient();
        const resp = await client.iam.listTenants();
        // A slow answer for a session that has since been replaced would put a
        // departed admin's tenant list in front of whoever signed in after
        // them. The listing belongs to the principal it was asked for.
        if (forSession !== authStore.sessionKey) return;
        discoveredTenants = tenantOptionsOf(resp?.tenants ?? []);
      } catch {
        // Not authorized to enumerate tenants (or the call failed). The server,
        // not this component, decides which tenants a principal may see; the
        // session's own tenant stays in the list either way.
      }
    })();
  });

  // ---------------------------------------------------------------------------
  // Authentication state + route guard.
  //
  // Three-valued model:
  //   - 'pending'        : initial mount; we haven't yet checked the server
  //                        whether the token is valid. Render a splash for
  //                        protected routes so we never flash protected
  //                        content before the check resolves.
  //   - 'authenticated'  : server confirmed the token is valid.
  //   - 'unauthenticated': no token, or server rejected it. Protected routes
  //                        redirect to /login.
  //
  // The header login/logout control reads this same state: 'authenticated'
  // shows Sign out; 'unauthenticated' shows Sign in; 'pending' shows neither.
  // Cross-tab logout flips this via the localStorage 'storage' event.
  // ---------------------------------------------------------------------------
  // authStatus is owned by the shared auth store (stores/auth.svelte.ts) so
  // the login-completion paths (passkey, PIV, self-register) can flip it
  // in-tab the instant the server returns tokens. Reading it through the store
  // getter keeps this template reactive to those transitions.
  const authStatus = $derived(authStore.status);

  // Routes that do NOT require authentication.
  const PUBLIC_ROUTES: ReadonlySet<string> = new Set([
    'login',
    'register',
    'invite-activate',
  ]);

  // ---------------------------------------------------------------------------
  // App-shell gate — SECURITY BOUNDARY, not just a layout choice.
  //
  // The full shell (header nav controls, tenant selector, and the sidebar with
  // every feature label) discloses the application's structure and fires
  // authenticated API calls on click. It must render ONLY when a server has
  // actually confirmed an authenticated session, on a route that isn't itself
  // a public auth surface. Every other case — 'pending' (still validating),
  // 'unauthenticated', or a PUBLIC_ROUTES entry — renders the minimal shell
  // below instead. This is intentionally the single gate for both the sidebar
  // and the header controls: do not add a second boolean elsewhere that could
  // drift out of sync with this one.
  // ---------------------------------------------------------------------------
  const showAppShell = $derived(
    authStatus === 'authenticated' && !PUBLIC_ROUTES.has(routerStore.name)
  );

  $effect(() => {
    if (isWailsRuntime()) {
      // Wails desktop mode runs embedded — auth is OS-level, always trusted.
      setAuthStatus('authenticated');
      return;
    }
    void validateSession();
    if (typeof window === 'undefined') return;
    // Cross-tab sync: a logout in another tab clears the token; we re-check
    // on every storage event so this tab also flips to unauthenticated.
    const onStorage = (e: StorageEvent): void => {
      if (e.key === 'quicbaas_token') void validateSession();
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  });

  // Route guard: when an unauthenticated user lands on a protected route
  // (whether via direct URL, hash change, or programmatic navigation), bounce
  // to /login. The check waits for authStatus to leave 'pending' so we don't
  // redirect during the initial validate round-trip.
  $effect(() => {
    if (authStatus !== 'unauthenticated') return;
    if (PUBLIC_ROUTES.has(routerStore.name)) return;
    routeLogin();
  });

  async function handleLogout(): Promise<void> {
    if (typeof window === 'undefined') return;
    const token = readAuthToken();
    try {
      const client = await getOriginSDKClient();
      await client.auth.logout(token);
    } catch {
      // Server-side revoke errors shouldn't block the UI from clearing local
      // state — see SDK doc-comment on AuthClient.logout for rationale.
    }
    setUnauthenticated();
    showToast('success', 'Signed out');
    routeLogin();
  }

  function handleLogin(): void {
    routeLogin();
  }

  // ---------------------------------------------------------------------------
  // Derived: current view label for breadcrumb
  // ---------------------------------------------------------------------------

  const activeViewLabel = $derived.by((): string => {
    for (const section of navSections) {
      const item = section.items.find((i) => i.id === navStore.activeView);
      if (item) return item.label;
    }
    return '';
  });

  // ---------------------------------------------------------------------------
  // Whether we're showing the job detail sub-view
  // ---------------------------------------------------------------------------

  const showJobDetail = $derived(
    navStore.activeView === 'jobs' && orchestratorStore.selectedJob !== null
  );

  // ---------------------------------------------------------------------------
  // New session management: hash router + SDK stores lifecycle
  // ---------------------------------------------------------------------------

  // (The token validation + route guard are handled by the AuthStatus
  // effect block above; no duplicate validation here.)

  // Active session for the session-detail route (looked up from store).
  // `$derived.by(fn)` evaluates the function reactively and stores the
  // RESULT — `$derived(fn)` would store the function reference itself,
  // which forces every read site to invoke it and creates a fresh function
  // identity on each parent render (a major source of cascading effect
  // re-runs in this app).
  // THE LIST IS A PAGE, so the routed session may not be on it: a row opened
  // from page three of the Sessions table names a record this store has never
  // read, and looking only in the cache answered "Session not found" for a
  // session that exists. resolveSession reads the cache first and asks the
  // server once when it misses.
  let routeSession = $state<SessionStatusResponse | null>(null);

  $effect(() => {
    if (routerStore.name !== 'session-detail') {
      routeSession = null;
      return;
    }
    const id = routerStore.params['id'] ?? '';
    // Keyed on the scope as well as the route: resolveSession answers null
    // for a read whose scope moved in flight (start-up validation does that
    // to a deep link), and the scope change re-runs this to ask again.
    const scope = readyScope();
    if (scope === '') return;
    // Held under the id and scope it was asked for, so a late answer for a
    // session the operator has already left — or a stale scope's null —
    // cannot land on the page.
    void resolveSession(id).then((session) => {
      if (routerStore.name !== 'session-detail') return;
      if ((routerStore.params['id'] ?? '') !== id) return;
      if (readyScope() !== scope) return;
      routeSession = session;
    });
  });

  const activeRouteSession = $derived(
    routerStore.name === 'session-detail' ? routeSession : null,
  );

  // When the job-detail route is active, make its job the selection. The
  // reads themselves (placeholder row, then the authoritative GetJobStatus)
  // are followJobRoute's; this effect decides WHEN. It depends on the route
  // and on readyScope(): a deep link's first read can be dropped because
  // start-up validation moved the session scope while it was in flight, and
  // the scope change is what re-runs this and asks again (go-quicbaas
  // "No job selected" on a fresh #/jobs/:id).
  $effect(() => {
    if (routerStore.name !== 'job-detail') return;
    const id = routerStore.params['id'] ?? '';
    if (readyScope() === '') return;
    followJobRoute(id);
  });



  // ---------------------------------------------------------------------------
  // Phone layout: the sidebar is a drawer, not a column.
  //
  // At phone width a 232px column leaves the page ~150px, so below the `md`
  // breakpoint the expanded sidebar floats over the content (with a backdrop)
  // and the collapsed one is hidden entirely; the header toggle opens it. It
  // starts closed on a phone, and choosing a page closes it again.
  // ---------------------------------------------------------------------------
  const PHONE_QUERY = '(max-width: 767px)';

  function isPhone(): boolean {
    return typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia(PHONE_QUERY).matches;
  }

  function closeDrawerOnPhone(): void {
    if (isPhone() && !navStore.sidebarCollapsed) toggleSidebar();
  }

  onMount(() => {
    closeDrawerOnPhone();
  });
</script>

<!-- Invite activation is a standalone public page — render it without the app shell. -->
{#if routerStore.name === 'invite-activate'}
  <InviteActivateView tenant={routerStore.params["tenant"] ?? ""} token={routerStore.params["token"] ?? ""} />
{:else if !showAppShell}
  <!--
    MINIMAL SHELL — no sidebar, no nav items, no tenant/user menu, no feature
    links. Covers every case that is not a confirmed authenticated session on
    a non-public route: the login/register pages themselves, the initial
    'pending' validate round-trip, and the brief 'unauthenticated' window on a
    protected route before the route-guard effect below redirects to /login.
    The protected view component is never mounted in this branch, so it can
    never fire an authenticated API call that 401s.
  -->
  <div class="flex h-screen flex-col overflow-hidden bg-base-100" data-testid="auth-shell">
    <header class="bg-base-200/80 border-base-300/50 flex h-12 shrink-0 items-center justify-center border-b backdrop-blur-sm">
      <span class="gradient-text text-lg font-bold tracking-tight select-none">QuicBaaS</span>
    </header>
    <main class="flex flex-1 items-center justify-center overflow-y-auto">
      {#if routerStore.name === 'register'}
        <RegisterView />
      {:else if routerStore.name === 'login'}
        <LoginView />
      {:else}
        <!-- Protected route with no confirmed session yet — the route guard
             effect redirects to /login on the next tick. Show a neutral splash
             instead of the protected view (which must never mount here). -->
        <div class="flex flex-col items-center gap-3">
          <span class="loading loading-spinner loading-md"></span>
          <span class="text-sm text-base-content/60">Checking session…</span>
        </div>
      {/if}
    </main>
  </div>
{:else}

<div class="flex h-screen flex-col overflow-hidden">

  <!-- =========================================================================
       HEADER
       ========================================================================= -->
  <header class="sticky top-0 z-30 border-b border-base-300 bg-base-100">
    <div class="flex h-13 items-center gap-3 px-3">

      <!-- Sidebar toggle -->
      <button
        class="btn btn-ghost btn-square btn-sm"
        onclick={toggleSidebar}
        aria-label="Toggle sidebar"
      >
        {#if navStore.sidebarCollapsed}
          <Menu class="h-5 w-5" />
        {:else}
          <ChevronLeft class="h-5 w-5" />
        {/if}
      </button>

      <!-- Brand -->
      <span class="gradient-text text-lg font-bold tracking-tight select-none">QuicBaaS</span>

      <!-- Connection badge -->
      <StatusBadge
        text={connectionStore.connected ? 'Connected' : 'Disconnected'}
        variant={connectionStore.connected ? 'success' : 'error'}
        pulse={!connectionStore.connected}
      />

      <!-- Breadcrumb -->
      <div class="flex min-w-0 flex-1 items-center border-l border-base-300 pl-4 max-sm:border-l-0 max-sm:pl-0">
        <div class="breadcrumbs hidden py-0 text-sm sm:block">
          <ul>
            <li class="text-base-content/40">QuicBaaS</li>
            {#if routerStore.name === 'dashboard'}
              <li class="text-base-content/40">Overview</li>
              <li class="font-medium">Dashboard</li>
            {:else if routerStore.name === 'attention'}
              <li class="text-base-content/40">Overview</li>
              <li class="font-medium">Needs you</li>
            {:else if routerStore.name === 'orchestration'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Dashboard</li>
            {:else if routerStore.name === 'jobs'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Jobs</li>
            {:else if routerStore.name === 'job-detail'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li><a href="#/jobs" class="text-base-content/60">Jobs</a></li>
              <li class="font-medium font-mono text-xs">{(routerStore.params['id'] ?? '').slice(0, 12)}…</li>
            {:else if routerStore.name === 'fleet'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Fleet</li>
            {:else if routerStore.name === 'fleet-node'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li><a href="#/fleet" class="text-base-content/60">Fleet</a></li>
              <li class="font-medium font-mono text-xs">{(routerStore.params['id'] ?? '').slice(0, 12)}…</li>
            {:else if routerStore.name === 'sessions'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Sessions</li>
            {:else if routerStore.name === 'session-detail'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li><a href="#/sessions" class="text-base-content/60">Sessions</a></li>
              <li class="font-medium font-mono text-xs">{(routerStore.params['id'] ?? '').slice(0, 14)}…</li>
            {:else if routerStore.name === 'tasks'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Tasks</li>
            {:else if routerStore.name === 'task-detail'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li><a href="#/tasks" class="text-base-content/60">Tasks</a></li>
              <li class="font-medium font-mono text-xs">{(routerStore.params['id'] ?? '').slice(0, 12)}…</li>
            {:else if routerStore.name === 'workflows'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Workflows</li>
            {:else if routerStore.name === 'events'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Live Events</li>
            {:else if routerStore.name === 'cost'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Cost Tracking</li>
            {:else if routerStore.name === 'inference'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Inference</li>
            {:else if routerStore.name === 'kv'}
              <li class="text-base-content/40">Data</li>
              <li class="font-medium">KV Store</li>
            {:else if routerStore.name === 'parameters'}
              <li class="text-base-content/40">Data</li>
              <li class="font-medium">Parameters</li>
            {:else if routerStore.name === 'vectors'}
              <li class="text-base-content/40">Data</li>
              <li class="font-medium">Vectors</li>
            {:else if routerStore.name === 'timeseries'}
              <li class="text-base-content/40">Data</li>
              <li class="font-medium">Time-Series</li>
            {:else if routerStore.name === 'objects'}
              <li class="text-base-content/40">Data</li>
              <li class="font-medium">Objects</li>
            {:else if routerStore.name === 'rag'}
              <li class="text-base-content/40">AI/ML</li>
              <li class="font-medium">RAG</li>
            {:else if routerStore.name === 'embeddings'}
              <li class="text-base-content/40">AI/ML</li>
              <li class="font-medium">Embeddings</li>
            {:else if routerStore.name === 'messaging'}
              <li class="text-base-content/40">Async</li>
              <li class="font-medium">Messaging</li>
            {:else if routerStore.name === 'scheduler'}
              <li class="text-base-content/40">Async</li>
              <li class="font-medium">Scheduler</li>
            {:else if routerStore.name === 'iam'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">IAM</li>
            {:else if routerStore.name === 'kms'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">KMS</li>
            {:else if routerStore.name === 'xkms-keys'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Key Store</li>
            {:else if routerStore.name === 'secrets'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Secrets</li>
            {:else if routerStore.name === 'certificates'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Certificates</li>
            {:else if routerStore.name === 'trust'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Trust</li>
            {:else if routerStore.name === 'crypto'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Crypto Console</li>
            {:else if routerStore.name === 'dek'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">DEKs</li>
            {:else if routerStore.name === 'dynamic-secrets'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Dynamic Secrets</li>
            {:else if routerStore.name === 'barrier'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Barrier</li>
            {:else if routerStore.name === 'tenant-barrier'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Tenant Barrier</li>
            {:else if routerStore.name === 'ceremony'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Ceremony</li>
            {:else if routerStore.name === 'bootstrap'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Bootstrap</li>
            {:else if routerStore.name === 'ssh-keys'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">SSH Keys</li>
            {:else if routerStore.name === 'my-sessions'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">My Sessions</li>
            {:else if routerStore.name === 'attestation'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Attestation</li>
            {:else if routerStore.name === 'oauth-apps'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">OAuth Apps</li>
            {:else if routerStore.name === 'identity-providers'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Identity Providers</li>
            {:else if routerStore.name === 'policy-tester'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Policy Tester</li>
            {:else if routerStore.name === 'impersonation'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">Impersonation</li>
            {:else if routerStore.name === 'iam-audit'}
              <li class="text-base-content/40">Security</li>
              <li class="font-medium">IAM Audit</li>
            {:else if routerStore.name === 'projects'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Projects</li>
            {:else if routerStore.name === 'accounts'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Accounts</li>
            {:else if routerStore.name === 'agents'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Agents</li>
            {:else if routerStore.name === 'prompts'}
              <li class="text-base-content/40">{FACTORY_CRUMB}</li>
              <li class="font-medium">Prompts</li>
            {:else if routerStore.name === 'cluster'}
              <li class="text-base-content/40">Cluster</li>
              <li class="font-medium">Dashboard</li>
            {:else if routerStore.name === 'nodes'}
              <li class="text-base-content/40">Cluster</li>
              <li class="font-medium">Nodes</li>
            {:else if routerStore.name === 'backup'}
              <li class="text-base-content/40">Cluster</li>
              <li class="font-medium">Backup</li>
            {:else if routerStore.name === 'cache'}
              <li class="text-base-content/40">Cluster</li>
              <li class="font-medium">Cache</li>
            {:else if routerStore.name === 'connection'}
              <li class="text-base-content/40">Settings</li>
              <li class="font-medium">Connection</li>
            {:else if activeViewLabel}
              <li class="font-medium">{activeViewLabel}</li>
            {/if}
            {#if showJobDetail && orchestratorStore.selectedJob}
              <li class="text-base-content/60">
                {orchestratorStore.selectedJob.description || orchestratorStore.selectedJob.job_id.slice(0, 8)}
              </li>
            {/if}
          </ul>
        </div>
      </div>

      <!-- Right controls -->
      <div class="flex items-center gap-1">
        <!-- Tenant selector — anchored top-right; the wrapper carries an
             explicit high z-index so the popover always layers above any
             page CTA (e.g. "Register Agent", "Put Key"). -->
        <div class="relative z-[1000]" data-testid="tenant-selector">
          <select
            class="select select-sm relative z-[1000] hidden w-auto max-w-[16rem] bg-base-100 md:block"
            value={orchestratorStore.activeTenantID}
            aria-label="Active tenant"
            onchange={(e) => {
              // One call. setActiveTenant announces the scope change, and every
              // store holding tenant-scoped data releases and refetches itself —
              // including fleetStore and sessionStore, which this handler used to
              // leave blank until the 30-second auxiliary poll caught up.
              setActiveTenant((e.target as HTMLSelectElement).value);
            }}
          >
            {#each tenantOptions as t (t.id)}
              <option value={t.id}>{t.name}</option>
            {/each}
          </select>
        </div>

        <!-- Theme toggle -->
        <button
          class="btn btn-ghost btn-square btn-sm"
          onclick={toggleTheme}
          aria-label="Toggle theme"
        >
          {#if themeStore.theme === 'dark'}
            <Sun class="h-4 w-4" />
          {:else}
            <Moon class="h-4 w-4" />
          {/if}
        </button>

        <!-- Login / Logout — driven by authStatus so it stays in sync with
             the route guard. 'pending' renders nothing (we don't yet know). -->
        {#if authStatus === 'authenticated'}
          <button
            class="btn btn-ghost btn-square btn-sm"
            onclick={() => { void handleLogout(); }}
            aria-label="Sign out"
            title="Sign out"
          >
            <LogOut class="h-4 w-4" />
          </button>
        {:else if authStatus === 'unauthenticated'}
          <button
            class="btn btn-ghost btn-square btn-sm"
            onclick={handleLogin}
            aria-label="Sign in"
            title="Sign in"
          >
            <LogIn class="h-4 w-4" />
          </button>
        {/if}
      </div>

    </div>
  </header>

  <!-- =========================================================================
       BODY: sidebar + content
       ========================================================================= -->
  <div class="relative flex flex-1 overflow-hidden">

    {#if !navStore.sidebarCollapsed}
      <!-- Phone only: the backdrop behind the navigation drawer. -->
      <button
        type="button"
        class="absolute inset-0 z-30 bg-black/40 md:hidden"
        aria-label="Close navigation"
        onclick={toggleSidebar}
      ></button>
    {/if}

    <!-- -----------------------------------------------------------------------
         SIDEBAR
         ----------------------------------------------------------------------- -->
    <aside
      class="flex shrink-0 flex-col overflow-hidden border-r border-base-300 bg-base-200 transition-all duration-200 max-md:absolute max-md:inset-y-0 max-md:left-0 max-md:z-40 max-md:shadow-xl"
      class:max-md:hidden={navStore.sidebarCollapsed}
      style:width={navStore.sidebarCollapsed ? '60px' : '232px'}
    >
      <nav class="flex-1 overflow-y-auto overflow-x-hidden pt-1 pb-4">
        {#each navSections as section}
          <!-- Section header — hidden when collapsed -->
          {#if !navStore.sidebarCollapsed}
            <div class="px-4 pt-5 pb-1.5">
              <span class="text-xs font-semibold text-base-content/60">
                {section.title}
              </span>
            </div>
          {:else}
            <div class="mx-3 my-2 border-t border-base-300"></div>
          {/if}

          {#each section.items as item}
            {@const NavIcon = item.icon}
            {@const isActive = navStore.activeView === item.id}
            <button
              class="mx-2 flex w-[calc(100%-1rem)] items-center gap-3 rounded-field px-2.5 py-1.5 text-sm transition-colors hover:bg-base-300/60"
              class:bg-base-300={isActive}
              class:text-base-content={true}
              class:font-medium={isActive}
              class:opacity-40={!available(item)}
              onclick={() => { if (available(item)) { navigate(item.id as ViewID); closeDrawerOnPhone(); } }}
              title={navStore.sidebarCollapsed ? item.label : undefined}
              aria-current={isActive ? 'page' : undefined}
            >
              <NavIcon
                class="h-4 w-4 shrink-0 {isActive ? 'text-primary' : ''}"
                strokeWidth={isActive ? 2 : 1.5}
              />
              {#if !navStore.sidebarCollapsed}
                <span class="truncate">{item.label}</span>
                {#if !available(item)}
                  <span class="badge badge-xs badge-ghost ml-auto">soon</span>
                {:else if item.id === 'attention' && attentionStore.total > 0}
                  <span class="badge badge-xs badge-error ml-auto" data-testid="attention-nav-badge">{attentionStore.total}</span>
                {/if}
              {/if}
            </button>
          {/each}
        {/each}
      </nav>
    </aside>

    <!-- -----------------------------------------------------------------------
         CONTENT AREA
         ----------------------------------------------------------------------- -->
    <main class="content-bg flex-1 overflow-hidden flex flex-col">

      <!-- Environmental alerts (agent offline, credential erroring, barrier
           sealed) render above every routed view — the same banner, whatever
           page the operator happens to be on. -->
      <AttentionBanner />

      <!-- Hash router drives all view rendering. URL is the single source of truth.
           'login' / 'register' / 'invite-activate' never reach this router: they
           render in the minimal auth shell above (showAppShell is false for
           every PUBLIC_ROUTES entry), so there are no branches for them here. -->
      {#if desktopRuntime && WEB_ONLY_VIEWS.has(routerStore.name)}
        <div class="flex-1 overflow-y-auto">
          <div class="p-6" role="status" data-testid="web-only-notice">
            <p class="text-sm text-base-content/70">{activeViewLabel || 'This page'} is available in the web console only; the desktop app does not provide it yet.</p>
          </div>
        </div>

      {:else if routerStore.name === 'dashboard'}
        <div class="flex-1 overflow-y-auto">
          <SystemDashboard />
        </div>

      {:else if routerStore.name === 'attention'}
        <div class="flex-1 overflow-y-auto">
          <AttentionView />
        </div>

      {:else if routerStore.name === 'orchestration'}
        <div class="flex-1 overflow-y-auto">
          <OrchestratorDashboard />
        </div>

      {:else if routerStore.name === 'jobs'}
        {#if showJobDetail}
          <div class="flex-1 overflow-y-auto">
            <JobDetailView />
          </div>
        {:else}
          <div class="flex-1 overflow-y-auto">
            <JobsView />
          </div>
        {/if}

      {:else if routerStore.name === 'job-detail'}
        <div class="flex-1 overflow-y-auto">
          <JobDetailView />
        </div>

      {:else if routerStore.name === 'fleet'}
        <div class="flex-1 overflow-y-auto">
          <FleetList />
        </div>

      {:else if routerStore.name === 'fleet-node'}
        <div class="flex-1 overflow-y-auto">
          <FleetNodeDetailView />
        </div>

      {:else if routerStore.name === 'sessions'}
        <div class="flex-1 overflow-hidden">
          <SessionList />
        </div>

      {:else if routerStore.name === 'session-detail'}
        {#if activeRouteSession !== null}
          <div class="flex-1 overflow-hidden">
            <SessionDetail session={activeRouteSession} />
          </div>
        {:else}
          <div class="flex flex-1 items-center justify-center text-base-content/30 text-sm">
            Session not found. It may have been closed or the ID is invalid.
          </div>
        {/if}

      {:else if routerStore.name === 'tasks'}
        <div class="flex-1 overflow-y-auto">
          <TasksView />
        </div>

      {:else if routerStore.name === 'task-detail'}
        <div class="flex-1 overflow-y-auto">
          <TaskDetailView />
        </div>

      {:else if routerStore.name === 'workflows'}
        <div class="flex-1 overflow-y-auto">
          <WorkflowsView />
        </div>

      {:else if routerStore.name === 'events'}
        <div class="flex-1 overflow-y-auto flex flex-col">
          <EventStreamView />
        </div>

      {:else if routerStore.name === 'cost'}
        <div class="flex-1 overflow-y-auto">
          <CostView />
        </div>

      {:else if routerStore.name === 'inference'}
        <div class="flex-1 overflow-y-auto">
          <InferenceView />
        </div>

      {:else if routerStore.name === 'rag'}
        <div class="flex-1 overflow-y-auto">
          <RAGView />
        </div>

      {:else if routerStore.name === 'embeddings'}
        <div class="flex-1 overflow-y-auto">
          <EmbeddingsView />
        </div>

      {:else if routerStore.name === 'messaging'}
        <div class="flex-1 overflow-y-auto">
          <MessagingView />
        </div>

      {:else if routerStore.name === 'scheduler'}
        <div class="flex-1 overflow-y-auto">
          <SchedulerView />
        </div>

      {:else if routerStore.name === 'kv'}
        <div class="flex-1 overflow-y-auto">
          <KVStoreView />
        </div>

      {:else if routerStore.name === 'parameters'}
        <div class="flex-1 overflow-y-auto">
          <ParametersView />
        </div>

      {:else if routerStore.name === 'vectors'}
        <div class="flex-1 overflow-y-auto">
          <VectorsView />
        </div>

      {:else if routerStore.name === 'timeseries'}
        <div class="flex-1 overflow-y-auto">
          <TimeSeriesView />
        </div>

      {:else if routerStore.name === 'objects'}
        <div class="flex-1 overflow-y-auto">
          <ObjectsView />
        </div>

      {:else if routerStore.name === 'iam'}
        <div class="flex-1 overflow-y-auto">
          <IAMView />
        </div>

      {:else if routerStore.name === 'kms'}
        <div class="flex-1 overflow-y-auto">
          <KMSView />
        </div>
      {:else if routerStore.name === 'xkms-keys'}
        <div class="flex-1 overflow-y-auto">
          <XKMSKeysView />
        </div>

      {:else if routerStore.name === 'secrets'}
        <div class="flex-1 overflow-y-auto">
          <SecretsView />
        </div>

      {:else if routerStore.name === 'certificates'}
        <div class="flex-1 overflow-y-auto">
          <CertificatesView />
        </div>

      {:else if routerStore.name === 'trust'}
        <div class="flex-1 overflow-y-auto">
          <TrustView />
        </div>

      {:else if routerStore.name === 'crypto'}
        <div class="flex-1 overflow-y-auto">
          <CryptoView />
        </div>

      {:else if routerStore.name === 'dek'}
        <div class="flex-1 overflow-y-auto">
          <DEKView />
        </div>

      {:else if routerStore.name === 'dynamic-secrets'}
        <div class="flex-1 overflow-y-auto">
          <DynamicSecretsView />
        </div>

      {:else if routerStore.name === 'barrier'}
        <div class="flex-1 overflow-y-auto">
          <BarrierView />
        </div>

      {:else if routerStore.name === 'tenant-barrier'}
        <div class="flex-1 overflow-y-auto">
          <TenantBarrierView />
        </div>

      {:else if routerStore.name === 'ceremony'}
        <div class="flex-1 overflow-y-auto">
          <CeremonyView />
        </div>

      {:else if routerStore.name === 'bootstrap'}
        <div class="flex-1 overflow-y-auto">
          <BootstrapView />
        </div>

      {:else if routerStore.name === 'ssh-keys'}
        <div class="flex-1 overflow-y-auto">
          <SSHKeysView />
        </div>

      {:else if routerStore.name === 'attestation'}
        <div class="flex-1 overflow-y-auto">
          <AttestationView />
        </div>

      {:else if routerStore.name === 'oauth-apps'}
        <div class="flex-1 overflow-y-auto">
          <OAuthAppsView />
        </div>
      {:else if routerStore.name === 'identity-providers'}
        <div class="flex-1 overflow-y-auto">
          <IdentityProvidersView />
        </div>
      {:else if routerStore.name === 'policy-tester'}
        <div class="flex-1 overflow-y-auto">
          <PolicyTesterView />
        </div>
      {:else if routerStore.name === 'impersonation'}
        <div class="flex-1 overflow-y-auto">
          <ImpersonationView />
        </div>
      {:else if routerStore.name === 'iam-audit'}
        <div class="flex-1 overflow-y-auto">
          <IAMAuditView />
        </div>

      {:else if routerStore.name === 'projects'}
        <div class="flex-1 overflow-y-auto">
          <ProjectsView />
        </div>

      {:else if routerStore.name === 'accounts'}
        <div class="flex-1 overflow-y-auto">
          <AccountsView />
        </div>

      {:else if routerStore.name === 'agents'}
        <div class="flex-1 overflow-y-auto">
          <AgentsView />
        </div>

      {:else if routerStore.name === 'prompts'}
        <div class="flex-1 overflow-y-auto">
          <PromptsView />
        </div>

      {:else if routerStore.name === 'cluster'}
        <div class="flex-1 overflow-y-auto">
          <ClusterDashboard />
        </div>

      {:else if routerStore.name === 'nodes'}
        <div class="flex-1 overflow-y-auto">
          <NodesView />
        </div>

      {:else if routerStore.name === 'backup'}
        <div class="flex-1 overflow-y-auto">
          <BackupView />
        </div>
      {:else if routerStore.name === 'cache'}
        <div class="flex-1 overflow-y-auto">
          <CacheView />
        </div>
      {:else if routerStore.name === 'connection'}
        <div class="flex-1 overflow-y-auto">
          <ConnectionView />
        </div>

      {:else}
        <div class="flex-1 overflow-y-auto">
          <ComingSoon title={activeViewLabel || 'Coming Soon'} />
        </div>
      {/if}

    </main>
  </div>

  <!-- =========================================================================
       STATUS BAR
       ========================================================================= -->
  <footer class="flex items-center justify-between gap-3 border-t border-base-300 bg-base-200 px-4 py-1.5 text-xs">
    <div class="flex min-w-0 items-center gap-3 truncate text-base-content/60">
      <span>{connectionStore.address || 'localhost:9443'}</span>
      {#if connectionStore.transport}
        <span class="badge badge-xs badge-ghost">{connectionStore.transport}</span>
      {/if}
    </div>
    <div class="flex items-center gap-3">
      {#if orchestratorStore.health}
        <StatusBadge
          text={orchestratorStore.health.unhealthy === 0 ? 'healthy' : `${orchestratorStore.health.unhealthy} unhealthy`}
          variant={orchestratorStore.health.unhealthy === 0 ? 'success' : 'warning'}
        />
      {/if}
      <span class="text-base-content/60">QuicBaaS v0.1.0</span>
    </div>
  </footer>

</div>

{/if}
