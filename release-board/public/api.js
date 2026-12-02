export class ApiError extends Error {
  constructor(message, { status = 0, code = "NETWORK_ERROR", details } = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export function createApiClient() {
  return {
    mode: "server",
    getState: () => request("/api/state"),
    createRelease: (input) => request("/api/releases", { method: "POST", body: input }),
    recordCheck: (releaseId, checkId, input) => request(
      `/api/releases/${encodeURIComponent(releaseId)}/checks/${encodeURIComponent(checkId)}`,
      { method: "PATCH", body: input },
    ),
    transition: (releaseId, input) => request(
      `/api/releases/${encodeURIComponent(releaseId)}/transitions`,
      { method: "POST", body: input },
    ),
    getExport: () => request("/api/export"),
    subscribe({ onChange, onOpen, onError }) {
      const events = new EventSource("/api/events");
      events.addEventListener("open", onOpen);
      events.addEventListener("ready", onOpen);
      events.addEventListener("change", (event) => {
        try {
          onChange(JSON.parse(event.data));
        } catch {
          onError(new Error("Ignored an invalid live update."));
        }
      });
      events.addEventListener("error", () => onError(new Error("Live connection interrupted.")));
      return () => events.close();
    },
  };
}

async function request(url, { method = "GET", body } = {}) {
  let response;
  try {
    response = await fetch(url, {
      method,
      headers: {
        Accept: "application/json",
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: "no-store",
    });
  } catch (error) {
    throw new ApiError("Cannot reach the local Release Board server.", { details: error.message });
  }
  let payload;
  try {
    payload = await response.json();
  } catch {
    throw new ApiError("The server returned an invalid response.", { status: response.status });
  }
  if (!response.ok) {
    throw new ApiError(payload.error?.message || `Request failed (${response.status}).`, {
      status: response.status,
      code: payload.error?.code || "REQUEST_FAILED",
      details: payload.error?.details,
    });
  }
  return payload;
}
