# Koda Genesis 001.1 — Google Cloud Run Deployment Guide

This document outlines the architecture, prerequisites, configuration, and manual steps required to deploy the Koda Go backend daemon to Google Cloud Run.

---

## 1. Architecture Overview

```
[ User Browser ]
       |
       +---> https://dist-two-wine-73.vercel.app (Static UI & Assets)
       |           |
       |           +---> Proxied via Vercel Rewrites (/api/*, /auth/*)
       |           |
       v           v
[ Google Cloud Run: koda-backend ]
       |-- Listen: 0.0.0.0:$PORT
       |-- Health Check: GET /api/v1/health
       |-- OAuth: /auth/google/login & /auth/google/callback (PKCE S256)
       |-- Session Vault: AES-256 encrypted local/ephemeral store
       |-- Outbound: Google AI Studio, Anthropic, OpenAI APIs
```

---

## 2. Ephemeral Storage Note

Cloud Run container instances provide an **in-memory ephemeral filesystem**. 
- In this initial phase, workspace project state and session memory will reset if the container instance restarts or scales to zero.
- For permanent cross-instance state persistence in a subsequent phase, mount a Google Cloud Storage bucket via Cloud Storage FUSE (`--execution-environment gen2`) or configure an external database.

---

## 3. Security & Credential Protection

- **Zero Secret Baking**: The `Dockerfile` and `.dockerignore` ensure no `.env` files or credentials are ever copied into container images.
- **Credential Storage**: Set credentials exclusively through Cloud Run environment variables or Google Cloud Secret Manager (`--set-secrets`).
- **OAuth Callback URL**: Must be configured as `https://<cloud-run-domain>/auth/google/callback` (or custom domain). Do NOT use localhost in production.
- **Google Client Secret Rotation**: If a previous secret was exposed in logs or transcripts, generate a new secret in Google Cloud Console (`Credentials > OAuth 2.0 Client IDs`) before production launch.

---

## 4. Google Cloud Setup Checklist

### Step 1: Set Active Project
```bash
gcloud config set project <YOUR_PROJECT_ID>
```

### Step 2: Enable Required APIs
```bash
gcloud services enable run.googleapis.com \
  artifactregistry.googleapis.com \
  cloudbuild.googleapis.com
```

### Step 3: Configure Budget Alert (Guardrail)
1. Navigate to Google Cloud Console: **Billing > Budgets & alerts**.
2. Create a budget (e.g. $5.00/month) with alerts at 50%, 90%, and 100%.

### Step 4: Build and Deploy Container to Cloud Run
```bash
# Build container image with Google Cloud Build
gcloud builds submit --tag gcr.io/<YOUR_PROJECT_ID>/koda-backend:0.1.0 .

# Deploy service with scale-to-zero and minimal footprint
gcloud run deploy koda-backend \
  --image gcr.io/<YOUR_PROJECT_ID>/koda-backend:0.1.0 \
  --platform managed \
  --region us-central1 \
  --allow-unauthenticated \
  --min-instances 0 \
  --max-instances 2 \
  --memory 512Mi \
  --cpu 1 \
  --set-env-vars "KODA_ALLOWED_HOSTS=dist-two-wine-73.vercel.app"
```

### Step 5: Configure Production OAuth Secret in Secret Manager
```bash
# Store new client secret safely
echo -n "YOUR_NEW_ROTATED_SECRET" | gcloud secrets create koda-google-client-secret --data-file=-

# Update Cloud Run service with secret
gcloud run services update koda-backend \
  --region us-central1 \
  --update-secrets "GOOGLE_CLIENT_SECRET=koda-google-client-secret:latest" \
  --update-env-vars "GOOGLE_CLIENT_ID=<YOUR_CLIENT_ID>,GOOGLE_REDIRECT_URL=https://<CLOUD_RUN_SERVICE_URL>/auth/google/callback"
```

### Step 6: Update Google Cloud Console OAuth Authorized Redirect URIs
1. In Google Cloud Console, open **APIs & Services > Credentials**.
2. Select your OAuth 2.0 Client ID.
3. Under **Authorized redirect URIs**, add:
   `https://<CLOUD_RUN_SERVICE_URL>/auth/google/callback`

---

## 5. Teardown / Deletion Instructions

To disable or completely remove deployed resources:
```bash
# Delete Cloud Run service
gcloud run services delete koda-backend --region us-central1 --quiet

# Delete container image
gcloud container images delete gcr.io/<YOUR_PROJECT_ID>/koda-backend:0.1.0 --quiet
```
