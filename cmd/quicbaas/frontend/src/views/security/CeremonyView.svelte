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
  import type { Component } from 'svelte';

  // PageHeader takes a Svelte 5 Component; lucide-svelte's icon classes do not
  // match that signature in the type checker, though they render the same.
  const HEADER_ICON = Users as unknown as Component<{ class?: string }>;
  import { APIError, createBarrierClient, isWailsRuntime } from '@quicbaas/sdk';
  import type {
    BarrierClient,
    BarrierQuorumChallenge as QuorumChallenge,
    BarrierQuorumOutcome as QuorumOutcome,
  } from '@quicbaas/sdk';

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

  // The quorum round goes through the typed @quicbaas/sdk BarrierClient, on
  // the same transport as the other security views (Wails inside the desktop
  // runtime, REST against the current origin otherwise).
  let clientPromise: Promise<BarrierClient> | null = null;
  function barrierClient(): Promise<BarrierClient> {
    if (clientPromise === null) {
      const baseURL = typeof window !== 'undefined' ? window.location.origin : '';
      clientPromise = createBarrierClient(isWailsRuntime() ? 'wails' : 'rest', { baseURL });
    }
    return clientPromise;
  }

  function errorMessage(e: unknown, fallback: string): string {
    if (e instanceof APIError) return `${e.status} ${e.message}`;
    return e instanceof Error ? e.message : fallback;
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
    if (choice === undefined) {
      quorumError = 'choose an operation';
      return;
    }
    beginning = true;
    try {
      const client = await barrierClient();
      challenge = await client.quorumBegin({
        domain: choice.domain,
        op: choice.op,
        username: username.trim(),
        ...(factor.trim() ? { factor: factor.trim() } : {}),
      });
    } catch (e) {
      challenge = null;
      quorumError = errorMessage(e, 'Quorum begin failed');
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
      const client = await barrierClient();
      const resp = await client.quorumSubmit({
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
      quorumError = errorMessage(e, 'Quorum submit failed');
    } finally {
      submitting = false;
    }
  }
</script>

<div class="p-6 space-y-6">
  <PageHeader
    title="Ceremony"
    subtitle="Quorum share submission"
    icon={HEADER_ICON}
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
