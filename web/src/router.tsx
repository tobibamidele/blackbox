import { createRootRoute, createRoute, createRouter, Link, Outlet, type RouterHistory } from "@tanstack/react-router";
import { Shell } from "./components/Shell";
import { Empty } from "./components/ui";
import { HomePage, TrendingPage } from "./routes/Home";
import { PoolPage } from "./routes/Pool";
import { InvestigationPage } from "./routes/Investigation";
import { CorpusPage } from "./routes/Corpus";

/** Builds the app's router. Tests pass a memory history; the browser uses the default. */
export function createAppRouter(history?: RouterHistory) {
  const rootRoute = createRootRoute({
    component: () => (
      <Shell>
        <Outlet />
      </Shell>
    ),
    notFoundComponent: () => (
      <div className="scroll">
        <Empty title="Page not found">
          <Link to="/" className="btn">
            Back to investigations
          </Link>
        </Empty>
      </div>
    ),
  });
  const home = createRoute({ getParentRoute: () => rootRoute, path: "/", component: HomePage });
  const trending = createRoute({ getParentRoute: () => rootRoute, path: "/trending", component: TrendingPage });
  const corpus = createRoute({ getParentRoute: () => rootRoute, path: "/corpus", component: CorpusPage });
  const pool = createRoute({
    getParentRoute: () => rootRoute,
    path: "/pool/$pool",
    component: function PoolRoute() {
      const { pool: address } = pool.useParams();
      return <PoolPage pool={address} key={address} />;
    },
  });
  const inv = createRoute({
    getParentRoute: () => rootRoute,
    path: "/i/$id",
    component: function InvestigationRoute() {
      const { id } = inv.useParams();
      return <InvestigationPage id={id} key={id} />;
    },
  });
  return createRouter({ routeTree: rootRoute.addChildren([home, trending, corpus, pool, inv]), history, defaultPreload: "intent" });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
