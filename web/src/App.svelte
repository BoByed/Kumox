<script lang="ts">
  import ConfigEditor from './lib/ConfigEditor.svelte';
  import {
    fetchState,
    patchConfig,
    subscribeEventStream,
    triggerScaleIn,
    triggerScaleOut
  } from './lib/api';
  import type { ControllerStatus, ScalingEvent, StrategyType } from './lib/types';

  let status = $state<ControllerStatus | null>(null);
  let sseConnected = $state(false);
  let busy = $state(false);
  let showConfigEditor = $state(false);
  let errorBanner = $state<string | null>(null);

  const workers = $derived(status?.workers ?? []);
  const hosts = $derived(status?.proxmox_hosts ?? []);
  const events = $derived([...(status?.recent_events ?? [])].reverse());

  $effect(() => {
    let active = true;

    fetchState()
      .then((initial) => {
        if (active) status = initial;
      })
      .catch((err: unknown) => {
        if (active) errorBanner = err instanceof Error ? err.message : 'Failed to load state';
      });

    const unsubscribe = subscribeEventStream({
      onState: (next) => {
        if (active) status = next;
      },
      onEvent: (ev: ScalingEvent) => {
        if (!active || !status) return;
        const prev = status.recent_events ?? [];
        if (!prev.some((item) => item.id === ev.id)) {
          status = { ...status, recent_events: [...prev.slice(-49), ev] };
        }
      },
      onStatusChange: (connected) => {
        if (active) sseConnected = connected;
      }
    });

    return () => {
      active = false;
      unsubscribe();
    };
  });

  async function toggleEnabled() {
    if (!status || busy) return;
    busy = true;
    errorBanner = null;
    try {
      status = await patchConfig({ enabled: !status.enabled });
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : 'Failed to toggle autoscaler';
    } finally {
      busy = false;
    }
  }

  async function selectStrategy(strategy: StrategyType) {
    if (!status || busy || status.strategy === strategy) return;
    busy = true;
    errorBanner = null;
    try {
      status = await patchConfig({ strategy });
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : 'Failed to update strategy';
    } finally {
      busy = false;
    }
  }

  async function handleScaleOut() {
    if (busy) return;
    busy = true;
    errorBanner = null;
    try {
      status = await triggerScaleOut();
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : 'Manual scale-out failed';
    } finally {
      busy = false;
    }
  }

  async function handleScaleIn() {
    if (busy) return;
    busy = true;
    errorBanner = null;
    try {
      status = await triggerScaleIn();
    } catch (err) {
      errorBanner = err instanceof Error ? err.message : 'Manual scale-in failed';
    } finally {
      busy = false;
    }
  }

  function formatTime(iso?: string): string {
    if (!iso) return '-';
    return new Date(iso).toLocaleTimeString();
  }

  function eventBadgeClass(type: ScalingEvent['type']): string {
    switch (type) {
      case 'scale_out':
        return 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30';
      case 'scale_in':
        return 'bg-violet-500/15 text-violet-300 border-violet-500/30';
      case 'auto_heal':
        return 'bg-amber-500/15 text-amber-300 border-amber-500/30';
      case 'bootstrap':
        return 'bg-sky-500/15 text-sky-300 border-sky-500/30';
      case 'error':
        return 'bg-rose-500/15 text-rose-300 border-rose-500/30';
      default:
        return 'bg-slate-700/50 text-slate-300 border-slate-600/50';
    }
  }
</script>

<div class="min-h-screen bg-slate-950 text-slate-100">
  <!-- Top Bar -->
  <header class="border-b border-slate-800 bg-slate-900/70 backdrop-blur">
    <div class="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-4 px-6 py-4">
      <div class="flex items-center gap-3">
        <div class="flex h-9 w-9 items-center justify-center rounded-lg bg-sky-500/20 font-bold text-sky-400 ring-1 ring-sky-500/40">
          K
        </div>
        <div>
          <h1 class="text-lg font-semibold tracking-tight">Kumox Control Plane</h1>
          <p class="text-xs text-slate-400">Kubernetes (kubeadm) + Proxmox LXC Custom Autoscaler</p>
        </div>
      </div>

      <div class="flex items-center gap-3">
        {#if status?.scaling_in_progress}
          <span class="flex items-center gap-1.5 rounded-full border border-amber-500/40 bg-amber-500/15 px-3 py-1 text-xs font-medium text-amber-300">
            <span class="h-2 w-2 animate-pulse rounded-full bg-amber-400"></span>
            Scaling in progress...
          </span>
        {/if}

        <span class="rounded-full border border-slate-700 bg-slate-800 px-3 py-1 text-xs font-medium uppercase text-slate-300">
          Mode: {status?.mode ?? 'connecting'}
        </span>

        <span
          class="flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium {sseConnected
            ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-300'
            : 'border-rose-500/40 bg-rose-500/10 text-rose-300'}"
        >
          <span class="h-2 w-2 rounded-full {sseConnected ? 'bg-emerald-400' : 'bg-rose-400'}"></span>
          {sseConnected ? 'SSE Live' : 'Disconnected'}
        </span>

        <button
          onclick={toggleEnabled}
          disabled={!status || busy}
          class="rounded-lg px-3.5 py-1.5 text-xs font-semibold transition disabled:opacity-50 {status?.enabled
            ? 'bg-emerald-500 text-slate-950 hover:bg-emerald-400'
            : 'bg-slate-700 text-slate-200 hover:bg-slate-600'}"
        >
          {status?.enabled ? 'Autoscaler: ON' : 'Autoscaler: PAUSED'}
        </button>
      </div>
    </div>
  </header>

  <main class="mx-auto max-w-7xl space-y-6 px-6 py-6">
    {#if errorBanner}
      <div class="rounded-lg border border-rose-500/40 bg-rose-500/10 px-4 py-3 text-sm text-rose-200">
        {errorBanner}
      </div>
    {/if}

    <!-- KPI Cards -->
    <section class="grid grid-cols-2 gap-4 md:grid-cols-5">
      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
        <p class="text-xs text-slate-400">Worker Nodes</p>
        <p class="mt-1 text-2xl font-semibold">
          {workers.length}
          <span class="text-sm font-normal text-slate-500">
            / {status?.min_nodes ?? '-'}–{status?.max_nodes ?? '-'}
          </span>
        </p>
      </div>

      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
        <p class="text-xs text-slate-400">Avg Cluster CPU</p>
        <p class="mt-1 text-2xl font-semibold text-sky-400">
          {status ? status.metrics.avg_cpu_percent.toFixed(1) : '--'}%
        </p>
      </div>

      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
        <p class="text-xs text-slate-400">Avg Cluster Memory</p>
        <p class="mt-1 text-2xl font-semibold text-indigo-400">
          {status ? status.metrics.avg_mem_percent.toFixed(1) : '--'}%
        </p>
      </div>

      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
        <p class="text-xs text-slate-400">Pending Pods</p>
        <p class="mt-1 text-2xl font-semibold {status && status.metrics.pending_pods > 0 ? 'text-amber-400' : 'text-slate-100'}">
          {status?.metrics.pending_pods ?? 0}
        </p>
      </div>

      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-4">
        <p class="text-xs text-slate-400">Cooldown Timer</p>
        <p class="mt-1 text-2xl font-semibold">
          {#if status?.in_cooldown}
            <span class="text-amber-300">{status.cooldown_remaining_sec}s</span>
          {:else}
            <span class="text-emerald-400">Ready</span>
          {/if}
        </p>
      </div>
    </section>

    <!-- Strategy & Manual Controls -->
    <section class="rounded-xl border border-slate-800 bg-slate-900/60 p-5">
      <div class="flex flex-wrap items-center justify-between gap-4">
        <div class="space-y-1">
          <h2 class="text-sm font-semibold text-slate-200">Allocation Strategy & Manual Override</h2>
          <p class="text-xs text-slate-400">
            Thresholds: Up &gt; {status?.scale_up_cpu_threshold ?? 75}% CPU / {status?.scale_up_memory_threshold ?? 75}% Mem ·
            Down &lt; {status?.scale_down_cpu_threshold ?? 30}% CPU / {status?.scale_down_memory_threshold ?? 30}% Mem
          </p>
        </div>

        <div class="flex flex-wrap items-center gap-3">
          <div class="inline-flex rounded-lg border border-slate-700 bg-slate-950 p-1">
            <button
              onclick={() => selectStrategy('balanced')}
              disabled={!status || busy}
              class="rounded-md px-3 py-1.5 text-xs font-medium transition {status?.strategy === 'balanced'
                ? 'bg-sky-500 text-slate-950'
                : 'text-slate-300 hover:text-white'}"
            >
              Balanced
            </button>
            <button
              onclick={() => selectStrategy('consolidation')}
              disabled={!status || busy}
              class="rounded-md px-3 py-1.5 text-xs font-medium transition {status?.strategy === 'consolidation'
                ? 'bg-sky-500 text-slate-950'
                : 'text-slate-300 hover:text-white'}"
            >
              Consolidation
            </button>
          </div>

          <button
            onclick={handleScaleOut}
            disabled={!status || busy || status.scaling_in_progress || workers.length >= status.max_nodes}
            class="rounded-lg bg-emerald-600 px-3.5 py-2 text-xs font-semibold text-white transition hover:bg-emerald-500 disabled:opacity-40"
          >
            + Scale Out
          </button>

          <button
            onclick={handleScaleIn}
            disabled={!status || busy || status.scaling_in_progress || workers.length <= status.min_nodes}
            class="rounded-lg bg-violet-600 px-3.5 py-2 text-xs font-semibold text-white transition hover:bg-violet-500 disabled:opacity-40"
          >
            - Scale In (Safe Drain)
          </button>

          <button
            onclick={() => (showConfigEditor = !showConfigEditor)}
            disabled={!status}
            class="rounded-lg border border-slate-700 bg-slate-800 px-3.5 py-2 text-xs font-semibold text-slate-200 transition hover:bg-slate-700 disabled:opacity-40"
          >
            {showConfigEditor ? 'Close Config' : 'Edit Config'}
          </button>
        </div>
      </div>

      {#if showConfigEditor}
        <ConfigEditor onApplied={(next) => (status = next)} />
      {/if}
    </section>

    <!-- Proxmox Hosts + K8s Workers -->
    <section class="grid grid-cols-1 gap-6 lg:grid-cols-3">
      <!-- Proxmox Hosts -->
      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-5">
        <h2 class="mb-4 text-sm font-semibold text-slate-200">Proxmox VE Hosts</h2>
        <div class="space-y-3">
          {#each hosts as host (host.name)}
            <div class="rounded-lg border border-slate-800 bg-slate-950/70 p-3.5">
              <div class="flex items-center justify-between">
                <span class="font-medium text-slate-100">{host.name}</span>
                <span class="text-xs {host.online ? 'text-emerald-400' : 'text-rose-400'}">
                  {host.online ? 'Online' : 'Offline'} · {host.active_lxc_count} LXC
                </span>
              </div>
              <div class="mt-2.5 space-y-1.5 text-xs text-slate-400">
                <div class="flex justify-between">
                  <span>CPU</span>
                  <span>{host.cpu_usage_percent.toFixed(1)}% ({host.total_cpu_cores} cores)</span>
                </div>
                <div class="h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                  <div class="h-full bg-sky-500" style="width: {Math.min(100, host.cpu_usage_percent)}%"></div>
                </div>
                <div class="flex justify-between pt-1">
                  <span>Memory</span>
                  <span>{host.mem_usage_percent.toFixed(1)}% ({host.used_memory_mb}/{host.total_memory_mb} MB)</span>
                </div>
                <div class="h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                  <div class="h-full bg-indigo-500" style="width: {Math.min(100, host.mem_usage_percent)}%"></div>
                </div>
              </div>
            </div>
          {:else}
            <p class="text-xs text-slate-500">Waiting for Proxmox telemetry...</p>
          {/each}
        </div>
      </div>

      <!-- K8s Workers Table -->
      <div class="rounded-xl border border-slate-800 bg-slate-900/60 p-5 lg:col-span-2">
        <h2 class="mb-4 text-sm font-semibold text-slate-200">Kubernetes Worker Nodes (LXC)</h2>
        <div class="overflow-x-auto">
          <table class="w-full text-left text-xs">
            <thead class="border-b border-slate-800 text-slate-400">
              <tr>
                <th class="pb-2.5 font-medium">Node</th>
                <th class="pb-2.5 font-medium">Host / VMID</th>
                <th class="pb-2.5 font-medium">IP</th>
                <th class="pb-2.5 font-medium">Status</th>
                <th class="pb-2.5 font-medium">CPU / Mem</th>
                <th class="pb-2.5 font-medium text-right">Pods</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-slate-800/70">
              {#each workers as w (w.name)}
                <tr class="hover:bg-slate-800/30">
                  <td class="py-3 font-medium text-slate-100">{w.name}</td>
                  <td class="py-3 text-slate-300">{w.proxmox_host} · {w.vmid}</td>
                  <td class="py-3 font-mono text-slate-400">{w.ip}</td>
                  <td class="py-3">
                    <span
                      class="rounded-full px-2 py-0.5 text-[11px] font-medium {w.ready
                        ? 'bg-emerald-500/15 text-emerald-300'
                        : 'bg-rose-500/15 text-rose-300'}"
                    >
                      {w.ready ? (w.unschedulable ? 'Cordoned' : 'Ready') : 'NotReady'}
                    </span>
                  </td>
                  <td class="py-3 text-slate-300">
                    {w.cpu_usage_percent.toFixed(1)}% / {w.mem_usage_percent.toFixed(1)}%
                  </td>
                  <td class="py-3 text-right text-slate-300">{w.pod_count}</td>
                </tr>
              {:else}
                <tr>
                  <td colspan="6" class="py-6 text-center text-slate-500">No worker nodes registered</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <!-- Live Event Log -->
    <section class="rounded-xl border border-slate-800 bg-slate-900/60 p-5">
      <div class="mb-3 flex items-center justify-between">
        <h2 class="text-sm font-semibold text-slate-200">Controller Event Log</h2>
        <span class="text-xs text-slate-500">Last updated: {formatTime(status?.last_updated)}</span>
      </div>
      <div class="max-h-64 space-y-2 overflow-y-auto pr-1">
        {#each events as ev (ev.id)}
          <div class="flex items-start justify-between gap-3 rounded-lg border border-slate-800/80 bg-slate-950/60 px-3 py-2 text-xs">
            <div class="flex items-center gap-2.5">
              <span class="rounded border px-2 py-0.5 font-mono text-[10px] uppercase {eventBadgeClass(ev.type)}">
                {ev.type}
              </span>
              <span class="text-slate-200">{ev.message}</span>
            </div>
            <span class="shrink-0 font-mono text-[11px] text-slate-500">{formatTime(ev.timestamp)}</span>
          </div>
        {:else}
          <p class="text-xs text-slate-500">No events recorded yet.</p>
        {/each}
      </div>
    </section>
  </main>
</div>
