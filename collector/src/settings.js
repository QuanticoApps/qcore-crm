// What the collector is held to. Not in worker.js, because Cloudflare takes every
// export of that file for a program and its local simulator refuses a plain value.

export const TO = "hi@quanticocrm.com"; // never taken from a request
export const FROM = "collector@notify.quanticocrm.com";
export const RESET_FROM = "password@notify.quanticocrm.com";

// How many of each form are taken in one day (UTC). One address signs up once,
// but may ask several things. everything is for all forms together: even 32 days
// of it stay under the 3,000 emails a month that the plan includes.
export const LIMITS = { everything: 90, all: 45, visitor: 15, email: { signup: 5, question: 15 } };
// Resets go to any address, so they are held tighter. To stop them alone, set
// all to 0: every CRM then says how to reset the password without an email.
export const RESET_LIMITS = { all: 30, visitor: 10, email: 3 };
