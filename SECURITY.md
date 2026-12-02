# Security

## Reporting a vulnerability

Please don't open a public issue. Report it privately through GitHub: on this repository's **Security** tab, choose **Report a vulnerability**. We'll answer within a few working days and keep you posted until it's fixed.

## What the SDK sends

The SDK sends Update Prompt only counts of calls: method, host, route or path, the consumer id you set, the minute and the number of calls. It never sends request or response bodies, header values, anything from the query string or IP addresses.

Your API key is sent only to the Usage API, in the `Authorization` header over HTTPS. The SDK refuses a base URL that isn't `https` (other than `http` to this machine) and doesn't follow redirects, so the key can't be sent elsewhere or unencrypted. The SDK never logs it or puts it in errors.
