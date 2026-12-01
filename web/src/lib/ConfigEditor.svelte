<script lang="ts">
  import { fetchConfig, patchConfig } from './api';
  import type {
    ControllerStatus,
    EditableConfigResponse,
    EditableProxmoxConfig,
    EditableScalerConfig
  } from './types';

  interface Props {
    onApplied: (next: ControllerStatus) => void;
  }

  let { onApplied }: Props = $props();

  let loading = $state(true);
  let saving = $state(false);
  let errorMsg = $state<string | null>(null);
  let successMsg = $state<string | null>(null);
  let meta = $state<{ configPath: string; persisted: boolean }>({
    configPath: '',
    persisted: false
  });
  let scalerForm = $state<EditableScalerConfig | null>(null);
  let proxmoxForm = $state<EditableProxmoxConfig | null>(null);

  function populateForm(res: EditableConfigResponse) {
    meta = { configPath: res.config_path, persisted: res.persisted };
    scalerForm = { ...res.scaler };
    proxmoxForm = { ...res.proxmox };
  }

  async function loadConfig() {
    loading = true;
    errorMsg = null;
    try {
      const res = await fetchConfig();
      populateForm(res);
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to load configuration';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void loadConfig();
  });

  async function handleSave(e: SubmitEvent) {
    e.preventDefault();
    if (!scalerForm || !proxmoxForm || saving) return;

    saving = true;
    errorMsg = null;
    successMsg = null;
    try {
      const updated = await patchConfig({
        enabled: scalerForm.enabled,
        strategy: scalerForm.strategy,
        min_nodes: Number(scalerForm.min_nodes),
        max_nodes: Number(scalerForm.max_nodes),
        scale_up_cpu_threshold: Number(scalerForm.scale_up_cpu_threshold),
        scale_up_memory_threshold: Number(scalerForm.scale_up_memory_threshold),
        scale_down_cpu_threshold: Number(scalerForm.scale_down_cpu_threshold),
        scale_down_memory_threshold: Number(scalerForm.scale_down_memory_threshold),
        polling_interval_sec: Number(scalerForm.polling_interval_sec),
        cooldown_period_sec: Number(scalerForm.cooldown_period_sec),
        scale_down_stabilization_window_sec: Number(scalerForm.scale_down_stabilization_window_sec),
        not_ready_timeout_sec: Number(scalerForm.not_ready_timeout_sec),
        join_ready_timeout_sec: Number(scalerForm.join_ready_timeout_sec),
        consolidation_host_max_utilization: Number(scalerForm.consolidation_host_max_utilization),
        max_join_retries: Number(scalerForm.max_join_retries),
        template_vmid: Number(proxmoxForm.template_vmid),
        vmid_range_start: Number(proxmoxForm.vmid_range_start),
        vmid_range_end: Number(proxmoxForm.vmid_range_end),
        worker_name_prefix: proxmoxForm.worker_name_prefix.trim(),
        network_bridge: proxmoxForm.network_bridge.trim(),
        storage: proxmoxForm.storage.trim(),
        cores: Number(proxmoxForm.cores),
        memory_mb: Number(proxmoxForm.memory_mb),
        disk_gb: Number(proxmoxForm.disk_gb)
      });
      onApplied(updated);
      const refreshed = await fetchConfig();
      populateForm(refreshed);
      successMsg = meta.persisted
        ? `Config saved to ${meta.configPath} & applied`
        : 'Config applied in-memory';
    } catch (err) {
      errorMsg = err instanceof Error ? err.message : 'Failed to save configuration';
    } finally {
      saving = false;
    }
  }
</script>

<div class="mt-5 border-t border-slate-800 pt-5">
  <div class="mb-4 flex flex-wrap items-center justify-between gap-2">
    <div>
      <h3 class="text-sm font-semibold text-slate-200">Runtime Configuration Editor</h3>
      <p class="text-xs text-slate-400">
        Changes validate immediately and apply live to the controller loop.
      </p>
    </div>

    <span
      class="rounded-full border px-3 py-1 text-xs font-medium {meta.persisted
        ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-300'
        : 'border-amber-500/40 bg-amber-500/10 text-amber-300'}"
    >
      {meta.persisted ? `Persisted to ${meta.configPath}` : 'In-memory only (no config file)'}
    </span>
  </div>

  {#if errorMsg}
    <div class="mb-4 rounded-lg border border-rose-500/40 bg-rose-500/10 px-3.5 py-2.5 text-xs text-rose-200">
      {errorMsg}
    </div>
  {/if}
  {#if successMsg}
    <div class="mb-4 rounded-lg border border-emerald-500/40 bg-emerald-500/10 px-3.5 py-2.5 text-xs text-emerald-200">
      {successMsg}
    </div>
  {/if}

  {#if loading}
    <p class="py-4 text-xs text-slate-400">Loading active configuration...</p>
  {:else if scalerForm && proxmoxForm}
    <form onsubmit={handleSave} class="space-y-6">
      <!-- Autoscaler Parameters -->
      <div>
        <h4 class="mb-3 text-xs font-semibold uppercase tracking-wider text-slate-400">
          Autoscaler Parameters
        </h4>
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          <label class="block text-xs">
            <span class="text-slate-400">Min Nodes</span>
            <input
              type="number"
              min="0"
              bind:value={scalerForm.min_nodes}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Max Nodes</span>
            <input
              type="number"
              min="0"
              bind:value={scalerForm.max_nodes}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Scale-Up CPU (%)</span>
            <input
              type="number"
              step="0.5"
              min="0"
              max="100"
              bind:value={scalerForm.scale_up_cpu_threshold}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Scale-Up Mem (%)</span>
            <input
              type="number"
              step="0.5"
              min="0"
              max="100"
              bind:value={scalerForm.scale_up_memory_threshold}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Scale-Down CPU (%)</span>
            <input
              type="number"
              step="0.5"
              min="0"
              max="100"
              bind:value={scalerForm.scale_down_cpu_threshold}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Scale-Down Mem (%)</span>
            <input
              type="number"
              step="0.5"
              min="0"
              max="100"
              bind:value={scalerForm.scale_down_memory_threshold}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Consolidation Cap (%)</span>
            <input
              type="number"
              step="0.5"
              min="0"
              max="100"
              bind:value={scalerForm.consolidation_host_max_utilization}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Polling Interval (s)</span>
            <input
              type="number"
              min="1"
              bind:value={scalerForm.polling_interval_sec}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Cooldown (s)</span>
            <input
              type="number"
              min="1"
              bind:value={scalerForm.cooldown_period_sec}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Stabilization Window (s)</span>
            <input
              type="number"
              min="1"
              bind:value={scalerForm.scale_down_stabilization_window_sec}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">NotReady Timeout (s)</span>
            <input
              type="number"
              min="1"
              bind:value={scalerForm.not_ready_timeout_sec}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Join Ready Timeout (s)</span>
            <input
              type="number"
              min="1"
              bind:value={scalerForm.join_ready_timeout_sec}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Max Join Retries</span>
            <input
              type="number"
              min="0"
              bind:value={scalerForm.max_join_retries}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
        </div>
      </div>

      <!-- Proxmox Worker Provisioning -->
      <div>
        <h4 class="mb-3 text-xs font-semibold uppercase tracking-wider text-slate-400">
          Proxmox Worker Provisioning
        </h4>
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          <label class="block text-xs">
            <span class="text-slate-400">Template VMID</span>
            <input
              type="number"
              min="1"
              bind:value={proxmoxForm.template_vmid}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">VMID Start</span>
            <input
              type="number"
              min="100"
              bind:value={proxmoxForm.vmid_range_start}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">VMID End</span>
            <input
              type="number"
              min="100"
              bind:value={proxmoxForm.vmid_range_end}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Worker Name Prefix</span>
            <input
              type="text"
              bind:value={proxmoxForm.worker_name_prefix}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Network Bridge</span>
            <input
              type="text"
              bind:value={proxmoxForm.network_bridge}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Storage</span>
            <input
              type="text"
              bind:value={proxmoxForm.storage}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">CPU Cores</span>
            <input
              type="number"
              min="1"
              bind:value={proxmoxForm.cores}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Memory (MB)</span>
            <input
              type="number"
              min="256"
              step="256"
              bind:value={proxmoxForm.memory_mb}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
          <label class="block text-xs">
            <span class="text-slate-400">Disk (GB)</span>
            <input
              type="number"
              min="1"
              bind:value={proxmoxForm.disk_gb}
              class="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100 focus:border-sky-500 focus:outline-none"
            />
          </label>
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-slate-800/80 pt-4">
        <p class="text-[11px] text-slate-500">
          Connection &amp; secret fields (<code>endpoints</code>, <code>token_secret</code>, <code>kubeconfig_path</code>, <code>prometheus.url</code>, <code>shared_secret</code>) remain managed in YAML.
        </p>

        <div class="flex items-center gap-2">
          <button
            type="button"
            onclick={loadConfig}
            disabled={loading || saving}
            class="rounded-lg border border-slate-700 bg-slate-800 px-3 py-1.5 text-xs font-medium text-slate-200 transition hover:bg-slate-700 disabled:opacity-50"
          >
            Reload
          </button>
          <button
            type="submit"
            disabled={saving}
            class="rounded-lg bg-sky-500 px-4 py-1.5 text-xs font-semibold text-slate-950 transition hover:bg-sky-400 disabled:opacity-50"
          >
            {saving ? 'Saving...' : 'Save & Apply'}
          </button>
        </div>
      </div>
    </form>
  {/if}
</div>
