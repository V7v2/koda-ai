// Vercel Serverless Function: GET /api/health
// System Health Check, Telemetry, and Uptime Monitoring Endpoint

const START_TIME = Date.now();

export default async function handler(req, res) {
  if (req.method !== "GET" && req.method !== "HEAD") {
    res.setHeader("Allow", "GET, HEAD");
    res.status(405).json({ code: "METHOD_NOT_ALLOWED", error: "GET or HEAD required" });
    return;
  }

  const memory = process.memoryUsage ? process.memoryUsage() : {};
  const uptimeSeconds = Math.floor((Date.now() - START_TIME) / 1000);

  // Response payload for uptime monitors (BetterStack, Datadog, UptimeRobot, Pingdom)
  const healthData = {
    status: "healthy",
    service: "koda-ai-workspace",
    version: "2.1.0-enterprise",
    timestamp: new Date().toISOString(),
    uptimeSeconds,
    environment: process.env.VERCEL_ENV || "production",
    region: process.env.VERCEL_REGION || "iad1",
    telemetry: {
      heapUsedMb: memory.heapUsed ? (memory.heapUsed / 1024 / 1024).toFixed(2) : "n/a",
      heapTotalMb: memory.heapTotal ? (memory.heapTotal / 1024 / 1024).toFixed(2) : "n/a",
      rssMb: memory.rss ? (memory.rss / 1024 / 1024).toFixed(2) : "n/a",
    },
    capabilities: {
      rateLimiting: "active",
      idempotencyGuard: "active",
      spendingCapProtections: "active",
      upstreamTimeoutSeconds: 28,
      modelCount: 5,
    },
  };

  res.setHeader("Cache-Control", "no-cache, no-store, must-revalidate");
  res.setHeader("X-Service-Status", "operational");
  res.status(200).json(healthData);
}
