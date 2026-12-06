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
  CeremonyView drives a holder's share submission to a barrier quorum round
  (go-qrdb v0.58.7, Tenant ruling A and OQ3 (b)). A round is two calls:

    1. POST /v1/barrier/quorum/begin   {domain, op, username, factor?}
       -> a one-use challenge (challenge_id, factor, nonce, expires_at).
    2. POST /v1/barrier/quorum/submit  {domain, op, username, challenge_id,
       factor, response, share} -> the round's progress (submitted/required).

  The factor response answers the challenge nonce; the share is the base64
  share the holder recovered from its envelope. The server counts each
  holder once per round.

  The /api/v1/init/* officer routes (officer list, claim-cert, officer-share
  claim, enroll-external-officer) were removed in go-qrdb v0.58.7 and have
  no counterpart here; officers are registered and claim their envelopes
  through the barrier officer routes.
-->
<script lang="ts">
  import { showToast } from '../../stores/toast.svelte.ts';
  import PageHeader from '../../components/core/PageHeader.svelte';
  import { Users } from 'lucide-svelte';

  // QuorumOpChoice pairs a quorum op with the key domain whose holders
  // answer it (go-qrdb pkg/seal: OpUnseal, OpSeal, OpRootToken, OpRekey in the
  // unseal domain; OpRecover in the recovery domain).
  interface QuorumOpChoice {
    label: string;
    domain: 'unseal' | 'recovery';
    op: 'unseal' | 'seal' | 'root-token' | 'rekey' | 'recover';
  }

  const opChoices: QuorumOpChoice[] = [
    { label: 'Unseal (unseal key)', domain: 'unseal', op: 'unseal' },
    { label: 'Seal (unseal key)', domain: 'unseal', op: 'seal' },
    { label: 'Root token (unseal key)', domain: 'unseal', op: 'root-token' },
    { label: 'Rekey (unseal key)', domain: 'unseal', op: 'rekey' },
    { label: 'Rekey (recovery key)', domain: 'recovery', op: 'rekey' },
    { label: 'Recover (recovery key)', domain: 'recovery', op: 'recover' },
  ];

  interface QuorumChallenge {
    challenge_id: string;
    domain: string;
    op: string;
    username: string;
    factor: string;
    nonce?: string;
    method_data?: Record<string, string>;
    expires_at?: string;
  }

  interface QuorumOutcome {
    domain: string;
    op: string;
    required: number;
    submitted: number;
    complete: boolean;
    root_token?: string;
  }

  function quorumURL(step: 'begin' | 'submit'): string {
    const base = typeof window !== 'undefined' ? window.location.origin : '';
    return `${base}/v1/barrier/quorum/${step}`;
  }

  async function postJSON<T>(url: string, body: unknown): Promise<T> {
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(body),
    });
    if (!resp.ok) {
      let msg = resp.statusText;
      try {
        const data = (await resp.json()) as { error?: string; message?: string };
        msg = data.error ?? data.message ?? msg;
      } catch { /* keep statusText */ }
      throw new Error(`${resp.status} ${msg}`);
    }
    return (await resp.json()) as T;
  }

  // ---------------------------------------------------------------------------
  // State
  // ---------------------------------------------------------------------------

  let opIndex = $state(0);
  let username = $state('');
  let factor = $state('');
  let challenge: QuorumChallenge | null = $state(null);
  let response = $state('');
  let share = $state('');
  let beginning = $state(false);
  let submitting = $state(false);
  let quorumError: string | null = $state(null);
  let outcome: QuorumOutcome | null = $state(null);

  async function beginRound(): Promise<void> {
    quorumError = null;
    outcome = null;
    if (!username.trim()) {
      quorumError = 'username is required';
      return;
    }
    const choice = opChoices[opIndex];
    beginning = true;
    try {
      const body: Record<string, string> = {
        domain: choice.domain,
        op: choice.op,
        username: username.trim(),
      };
      if (factor.trim()) body.factor = factor.trim();
      challenge = await postJSON<QuorumChallenge>(quorumURL('begin'), body);
    } catch (e) {
      challenge = null;
      quorumError = e instanceof Error ? e.message : 'Quorum begin failed';
    } finally {
      beginning = false;
    }
  }

  async function submitShare(): Promise<void> {
    quorumError = null;
    if (challenge === null) {
      quorumError = 'begin the quorum challenge first';
      return;
    }
    if (!share.trim()) {
      quorumError = 'share is required';
      return;
    }
    submitting = true;
    try {
      const resp = await postJSON<QuorumOutcome>(quorumURL('submit'), {
        domain: challenge.domain,
        op: challenge.op,
        username: challenge.username,
        challenge_id: challenge.challenge_id,
        factor: challenge.factor,
        response: response.trim(),
        share: share.trim(),
      });
      outcome = resp;
      showToast({
        message: resp.complete
          ? `Quorum ${resp.op} complete`
          : `Share accepted (${resp.submitted}/${resp.required})`,
        type: 'success',
      });
      // A challenge is one-use: the next holder begins a fresh one.
      challenge = null;
      response = '';
      share = '';
    } catch (e) {
      quorumError = e instanceof Error ? e.message : 'Quorum submit failed';
    } finally {
      submitting = false;
    }
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader
    title="Ceremony"
    subtitle="Quorum share submission"
    icon={Users}
  />

  <div class="card bg-base-200 rounded-box">
    <div class="card-body p-6 gap-4">
      <h2 class="text-lg font-semibold">Submit a Share</h2>

      {#if quorumError !== null}
        <div class="alert alert-error text-sm" role="alert">{quorumError}</div>
      {/if}

      <form
        class="space-y-3"
        data-testid="ceremony-quorum-begin"
        onsubmit={(e) => { e.preventDefault(); void beginRound(); }}
      >
        <div class="form-control">
          <label class="label label-text" for="ceremony-quorum-op">Operation</label>
          <select
            id="ceremony-quorum-op"
            class="select select-bordered select-sm"
            bind:value={opIndex}
          >
            {#each opChoices as c, i (c.label)}
              <option value={i}>{c.label}</option>
            {/each}
          </select>
        </div>
        <div class="form-control">
          <label class="label label-text" for="ceremony-quorum-username">Username</label>
          <input
            id="ceremony-quorum-username"
            class="input input-bordered input-sm font-mono"
            type="text"
            bind:value={username}
          />
        </div>
        <div class="form-control">
          <label class="label label-text" for="ceremony-quorum-factor">Factor (optional)</label>
          <input
            id="ceremony-quorum-factor"
            class="input input-bordered input-sm font-mono"
            type="text"
            placeholder="holder's designated factor"
            bind:value={factor}
          />
        </div>
        <button class="btn btn-primary btn-sm" type="submit" disabled={beginning}>
          {beginning ? 'Requesting...' : 'Begin'}
        </button>
      </form>

      {#if challenge !== null}
        <div class="space-y-1 text-sm" data-testid="ceremony-quorum-challenge">
          <div>Challenge: <code class="font-mono">{challenge.challenge_id}</code></div>
          <div>Factor: <code class="font-mono">{challenge.factor}</code></div>
          {#if challenge.nonce}
            <div>Nonce: <code class="font-mono break-all">{challenge.nonce}</code></div>
          {/if}
          {#if challenge.expires_at}
            <div>Expires: {challenge.expires_at}</div>
          {/if}
        </div>

        <form
          class="space-y-3"
          data-testid="ceremony-quorum-submit"
          onsubmit={(e) => { e.preventDefault(); void submitShare(); }}
        >
          <div class="form-control">
            <label class="label label-text" for="ceremony-quorum-response">Factor response (base64)</label>
            <textarea
              id="ceremony-quorum-response"
              class="textarea textarea-bordered textarea-sm font-mono"
              rows="3"
              bind:value={response}
            ></textarea>
          </div>
          <div class="form-control">
            <label class="label label-text" for="ceremony-quorum-share">Share (base64)</label>
            <textarea
              id="ceremony-quorum-share"
              class="textarea textarea-bordered textarea-sm font-mono"
              rows="3"
              bind:value={share}
            ></textarea>
          </div>
          <button class="btn btn-primary btn-sm" type="submit" disabled={submitting}>
            {submitting ? 'Submitting...' : 'Submit Share'}
          </button>
        </form>
      {/if}

      {#if outcome !== null}
        <div class="alert alert-info text-sm" role="status" data-testid="ceremony-quorum-outcome">
          <span>
            {outcome.op}: {outcome.submitted}/{outcome.required}
            {outcome.complete ? '(complete)' : '(waiting for more holders)'}
          </span>
        </div>
        {#if outcome.root_token}
          <div class="text-sm" data-testid="ceremony-quorum-root-token">
            One-time root token: <code class="font-mono break-all">{outcome.root_token}</code>
          </div>
        {/if}
      {/if}
    </div>
  </div>
</div>
