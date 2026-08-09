const HEALTH_PATH = "/health";

export default {
  async fetch(request): Promise<Response> {
    const { pathname } = new URL(request.url);

    if (request.method === "GET" && pathname === HEALTH_PATH) {
      return Response.json({ status: "ok" });
    }

    return new Response("Not Found", { status: 404 });
  },
} satisfies ExportedHandler<Env>;
