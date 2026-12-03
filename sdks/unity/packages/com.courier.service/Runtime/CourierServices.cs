// Service package facade: takes the L2 channel from CourierClient and assembles the domain services (announcement/support/real-name/app status).
// Dependency direction service→core (enforced by both asmdef and package.json); core is unaware of this package.
// Push-channel frame parsing lives in SseParser; the SSE streaming itself belongs to the L3 adapter (engine choke point).
using Courier;
using Courier.Core;

namespace Courier.Service
{
    public sealed class CourierServices
    {
        public AnnouncementService Announcements { get; }
        public SupportService Support { get; }
        public RealNameService RealName { get; }
        public AppService App { get; }
        public AppConfigService Config { get; }
        public BrandingService Branding { get; }
        public PlayerService Player { get; }
        public AssistantService Assistant { get; }
        public PaymentService Payments { get; }
        public MailService Mail { get; }
        public CdkService Cdk { get; }

        public CourierServices(CourierClient client)
        {
            var api = client.Api;
            Announcements = new AnnouncementService(api, client.Config?.Language);
            Support = new SupportService(api);
            RealName = new RealNameService(api);
            App = new AppService(api);
            Config = new AppConfigService(api);
            Branding = new BrandingService(api);
            Player = new PlayerService(api);
            Assistant = new AssistantService(api);
            Payments = new PaymentService(api);
            Mail = new MailService(api);
            Cdk = new CdkService(api);
        }
    }
}
