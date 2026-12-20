import "@cloudscape-design/global-styles/index.css";
import "./styles/console-chrome.css";
import React from "react";
import ReactDOM from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import App from "./App";
import { shouldRetryQuery } from "./api";
import { applyAwsConsoleTheme } from "./theme";

applyAwsConsoleTheme();

const qc = new QueryClient({
  defaultOptions: {
    queries: {
      retry: shouldRetryQuery,
    },
  },
});
ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <QueryClientProvider client={qc}>
      <App />
    </QueryClientProvider>
  </React.StrictMode>,
);
