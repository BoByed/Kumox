import type {
  ControllerStatus,
  EditableConfigResponse,
  RuntimeConfigUpdate,
  ScalingEvent
} from './types';

async function requestJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers ?? {})
    },
    ...init
  });
  const body = (await res.json().catch(() => ({}))) as T & { error?: string };
  if (!res.ok) {
    throw new Error(body.error ?? `Request failed (${res.status})`);
  }
  return body;
}

export function fetchState(): Promise<ControllerStatus> {
  return requestJSON<ControllerStatus>('/api/state');
}

export function fetchConfig(): Promise<EditableConfigResponse> {
  return requestJSON<EditableConfigResponse>('/api/config');
}

export function patchConfig(update: RuntimeConfigUpdate): Promise<ControllerStatus> {
  return requestJSON<ControllerStatus>('/api/config', {
    method: 'PATCH',
    body: JSON.stringify(update)
  });
}

export function triggerScaleOut(): Promise<ControllerStatus> {
  return requestJSON<ControllerStatus>('/api/scale/out', { method: 'POST' });
}

export function triggerScaleIn(): Promise<ControllerStatus> {
  return requestJSON<ControllerStatus>('/api/scale/in', { method: 'POST' });
}

export interface StreamHandlers {
  onState: (status: ControllerStatus) => void;
  onEvent: (event: ScalingEvent) => void;
  onStatusChange: (connected: boolean) => void;
}

export function subscribeEventStream(handlers: StreamHandlers): () => void {
  const es = new EventSource('/api/events/stream');

  es.onopen = () => handlers.onStatusChange(true);
  es.onerror = () => handlers.onStatusChange(false);

  es.addEventListener('state', (msg) => {
    try {
      const data = JSON.parse((msg as MessageEvent).data) as ControllerStatus;
      handlers.onState(data);
    } catch {
      // Ignore malformed SSE frame
    }
  });

  es.addEventListener('event', (msg) => {
    try {
      const ev = JSON.parse((msg as MessageEvent).data) as ScalingEvent;
      handlers.onEvent(ev);
    } catch {
      // Ignore malformed SSE frame
    }
  });

  return () => {
    es.close();
    handlers.onStatusChange(false);
  };
}
