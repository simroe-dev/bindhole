// For ESLint, which cannot look into .vue files. vue-tsc finds the real types.
declare module "*.vue" {
  import type { DefineComponent } from "vue";
  const component: DefineComponent;
  export default component;
}
