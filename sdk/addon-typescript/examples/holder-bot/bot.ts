// An example of an addon of the Mikan panel that runs the service's bot: the menu, the purchases
// and the notices, on the TypeScript SDK. Node strips the types itself: node bot.ts
import { holder } from "./src/holder.ts";

process.exit(await holder().run());
