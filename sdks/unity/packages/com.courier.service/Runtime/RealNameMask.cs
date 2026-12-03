// Real-name masking rules (contract realname.md "UI display: always masked").
// The single canonical implementation across the SDK; integrators must not invent their own: names keep the family name, rest as *; ID
// numbers keep the first 3 and last 4 digits, middle as *. Pure functions, platform-independent (dotnet testable), shared by UI panels and integrators.
using System.Text;

namespace Courier.Service
{
    public static class RealNameMask
    {
        /// <summary>Name: keep the family name (first character), the rest as * (张三 → 张\*, 李四喜 → 李\*\*).</summary>
        public static string MaskName(string name)
        {
            if (string.IsNullOrEmpty(name))
            {
                return "";
            }
            var sb = new StringBuilder(name.Length);
            sb.Append(name[0]);
            for (var i = 1; i < name.Length; i++)
            {
                sb.Append('*');
            }
            return sb.ToString();
        }

        /// <summary>ID number: keep the first 3 and last 4, middle as * (110101199001011234 → 110\*\*\*\*\*\*\*\*\*\*\*\*1234).
        /// Abnormal length (not 8+): emit only *, never echo any part of the original.</summary>
        public static string MaskIdNumber(string idNumber)
        {
            if (string.IsNullOrEmpty(idNumber))
            {
                return "";
            }
            if (idNumber.Length < 8)
            {
                var all = new StringBuilder(idNumber.Length);
                for (var i = 0; i < idNumber.Length; i++)
                {
                    all.Append('*');
                }
                return all.ToString();
            }
            var sb = new StringBuilder(idNumber.Length);
            sb.Append(idNumber, 0, 3);
            for (var i = 3; i < idNumber.Length - 4; i++)
            {
                sb.Append('*');
            }
            sb.Append(idNumber, idNumber.Length - 4, 4);
            return sb.ToString();
        }
    }
}
