using Transporter.Seed;

namespace Transporter.Tests;

public class SeederTests
{
    [Fact]
    public async Task Seeder_WritesFixedScenario()
    {
        var port = new FakePort();
        await Seeder.RunAsync(port, CancellationToken.None);

        var day = TimeSpan.FromHours(24);
        var half = TimeSpan.FromMinutes(30);
        Assert.Equal(
            [
                "lock pad-1 away-team 99",
                "reminder pad-1 CalibrateEmitters " + day + " " + day,
                "lock pad-2 cargo 97",
                "reminder pad-2 CalibrateEmitters " + day + " " + day,
                "lock pad-3 idle 100",
                "reminder pad-3 CalibrateEmitters " + day + " " + day,
                "timer pad-1 BufferCheck BufferCheck " + half + " " + half,
            ],
            port.Calls);
    }
}
